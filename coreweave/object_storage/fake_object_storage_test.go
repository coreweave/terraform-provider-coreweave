package objectstorage_test

import (
	"context"
	"encoding/xml"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"buf.build/gen/go/coreweave/cwobject/connectrpc/go/v2/cwobject/v1/cwobjectv1connect"
	cwobjectv1 "buf.build/gen/go/coreweave/cwobject/protocolbuffers/go/cwobject/v1"
	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	objectstorage "github.com/coreweave/terraform-provider-coreweave/coreweave/object_storage"
	"github.com/coreweave/terraform-provider-coreweave/internal/provider"
	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// localTestWait replaces production waits in Terraform tests that run against
// fakeObjectStorage.
const localTestWait = 10 * time.Millisecond

// localTestProvider is the CoreWeave provider with its Object Storage
// resources' waits shortened to wait. Terraform tests run a separate terraform
// process over loopback HTTP, so they can't use a testing/synctest fake clock.
type localTestProvider struct {
	*provider.CoreweaveProvider

	wait time.Duration
}

func (p localTestProvider) Resources(ctx context.Context) []func() resource.Resource {
	constructors := p.CoreweaveProvider.Resources(ctx)
	for i, construct := range constructors {
		constructors[i] = func() resource.Resource {
			return objectstorage.WithLocalTestTiming(construct(), p.wait)
		}
	}

	return constructors
}

// localTestProviderFactories returns provider factories for Terraform tests
// against fakeObjectStorage. Live acceptance tests must use
// provider.TestProtoV6ProviderFactories.
func localTestProviderFactories(t *testing.T) map[string]func() (tfprotov6.ProviderServer, error) {
	t.Helper()

	coreweaveProvider, ok := provider.New("test")().(*provider.CoreweaveProvider)
	if !ok {
		t.Fatal("provider.New() did not return a *provider.CoreweaveProvider")
	}

	return map[string]func() (tfprotov6.ProviderServer, error){
		"coreweave": providerserver.NewProtocol6WithError(localTestProvider{CoreweaveProvider: coreweaveProvider, wait: localTestWait}),
	}
}

// S3 operation names recorded by fakeObjectStorage.
const (
	opListBuckets         = "ListBuckets"
	opCreateBucket        = "CreateBucket"
	opHeadBucket          = "HeadBucket"
	opDeleteBucket        = "DeleteBucket"
	opGetBucketLocation   = "GetBucketLocation"
	opPutBucketTagging    = "PutBucketTagging"
	opGetBucketTagging    = "GetBucketTagging"
	opDeleteBucketTagging = "DeleteBucketTagging"
	opPutBucketPolicy     = "PutBucketPolicy"
	opGetBucketPolicy     = "GetBucketPolicy"
	opDeleteBucketPolicy  = "DeleteBucketPolicy"
	opPutBucketVersioning = "PutBucketVersioning"
	opGetBucketVersioning = "GetBucketVersioning"

	opPutBucketLifecycleConfiguration = "PutBucketLifecycleConfiguration"
	opGetBucketLifecycleConfiguration = "GetBucketLifecycleConfiguration"
	// S3 names the delete operation without the Configuration suffix.
	opDeleteBucketLifecycle = "DeleteBucketLifecycle"
)

// implementedS3Operations lists the S3 operations fakeObjectStorage serves.
var implementedS3Operations = map[string]bool{
	opListBuckets:         true,
	opCreateBucket:        true,
	opHeadBucket:          true,
	opDeleteBucket:        true,
	opGetBucketLocation:   true,
	opPutBucketTagging:    true,
	opGetBucketTagging:    true,
	opDeleteBucketTagging: true,
	opPutBucketPolicy:     true,
	opGetBucketPolicy:     true,
	opDeleteBucketPolicy:  true,
	opPutBucketVersioning: true,
	opGetBucketVersioning: true,

	opPutBucketLifecycleConfiguration: true,
	opGetBucketLifecycleConfiguration: true,
	opDeleteBucketLifecycle:           true,
}

// S3 subresource query keys that select a bucket subresource.
const (
	queryLocation   = "location"
	queryTagging    = "tagging"
	queryPolicy     = "policy"
	queryVersioning = "versioning"
	queryLifecycle  = "lifecycle"
)

// fakeObjectStorage is a loopback CoreWeave AI Object Storage endpoint for
// Terraform tests. It serves the CWObject credential exchange with dummy
// credentials and a stateful subset of the S3 API on one URL, and records
// every S3 request it receives.
//
// It implements only the operations in implementedS3Operations. Any other
// request fails with 501 Not Implemented and names the request, even for a
// missing bucket, so a test that needs a new operation fails clearly until the
// operation is added here.
type fakeObjectStorage struct {
	cwobjectv1connect.UnimplementedCWObjectHandler

	URL  string
	zone string

	mu       sync.Mutex
	buckets  map[string]*fakeS3Bucket
	log      []*fakeS3Request
	failures map[string][]fakeS3Error
}

// fakeS3Bucket is the stored state of one bucket.
type fakeS3Bucket struct {
	// zone is the location the create request asked for.
	zone       string
	tags       map[string]string
	policy     string
	versioning string
	// lifecycle is the lifecycle configuration document as the last
	// PutBucketLifecycleConfiguration sent it. It is empty when the bucket
	// has no lifecycle configuration.
	lifecycle string
}

// s3Tagging is the XML body of PutBucketTagging and GetBucketTagging.
type s3Tagging struct {
	XMLName xml.Name `xml:"http://s3.amazonaws.com/doc/2006-03-01/ Tagging"`
	TagSet  s3TagSet `xml:"TagSet"`
}

type s3TagSet struct {
	Tags []s3Tag `xml:"Tag"`
}

type s3Tag struct {
	Key   string `xml:"Key"`
	Value string `xml:"Value"`
}

// fakeS3Request is one S3 request as the fake received it.
type fakeS3Request struct {
	Operation string
	Bucket    string
	Body      string
	// Status is the HTTP status the fake returned.
	Status int
	// ErrorCode is the S3 error code in the response body, such as
	// NoSuchBucket. It is empty when the request succeeded, and for a
	// failed HEAD request, whose response has no body to carry a code.
	ErrorCode string
}

type fakeS3Error struct {
	status  int
	code    string
	message string
}

// newFakeObjectStorage starts a fake with a default bucket zone and points the
// provider's API and S3 endpoints at it with a dummy token. Because it sets
// environment variables, the calling test must not run in parallel.
func newFakeObjectStorage(t *testing.T, zone string) *fakeObjectStorage {
	t.Helper()

	fake := &fakeObjectStorage{
		zone:     zone,
		buckets:  map[string]*fakeS3Bucket{},
		failures: map[string][]fakeS3Error{},
	}

	rpcMux := http.NewServeMux()
	rpcServer := connect.NewServer()
	cwobjectv1connect.RegisterCWObjectHandler(rpcServer, fake)
	connecthttp.Mount(rpcMux, rpcServer, connecthttp.WithReadMaxBytes(0))

	// http.ServeMux cleans the path and redirects before its handler runs, so
	// "/bucket//" would reach the fake as the bucket request "/bucket/". Only
	// Connect requests go through the mux. S3 requests reach serveS3 with the
	// path the client sent.
	rpcPrefix := "/" + cwobjectv1connect.CWObjectName + "/"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, rpcPrefix) {
			rpcMux.ServeHTTP(w, r)
			return
		}
		fake.serveS3(w, r)
	}))
	t.Cleanup(server.Close)
	t.Cleanup(func() { t.Logf("fake S3 requests: %s", fake.summary()) })
	fake.URL = server.URL

	t.Setenv("COREWEAVE_API_ENDPOINT", server.URL)
	t.Setenv("COREWEAVE_S3_ENDPOINT", server.URL)
	t.Setenv("COREWEAVE_API_TOKEN", "fake-token")

	return fake
}

// CreateAccessKeyFromApiToken issues the dummy S3 credentials the provider uses to
// sign requests to the fake.
func (f *fakeObjectStorage) CreateAccessKeyFromApiToken( //nolint:staticcheck // ST1003: Match the generated CWObjectClient method.
	_ context.Context,
	_ *cwobjectv1.CreateAccessKeyFromApiTokenRequest,
) (*cwobjectv1.CreateAccessKeyFromApiTokenResponse, error) {
	return &cwobjectv1.CreateAccessKeyFromApiTokenResponse{
		AccessKeyId:     "test-access-key",
		SecretAccessKey: "test-secret-key",
		Expiration:      timestamppb.New(time.Now().Add(time.Hour)),
	}, nil
}

// failNext makes the next request for operation fail with an S3 error. Each
// further call fails one more request. Failed requests are still recorded and
// don't change stored state.
func (f *fakeObjectStorage) failNext(operation string, status int, code, message string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.failures[operation] = append(f.failures[operation], fakeS3Error{status: status, code: code, message: message})
}

// requests returns a copy of every S3 request received so far, in arrival
// order.
func (f *fakeObjectStorage) requests() []fakeS3Request {
	f.mu.Lock()
	defer f.mu.Unlock()

	out := make([]fakeS3Request, len(f.log))
	for i, request := range f.log {
		out[i] = *request
	}

	return out
}

// bucket returns a copy of the stored state of the named bucket, and whether
// the bucket exists.
func (f *fakeObjectStorage) bucket(name string) (fakeS3Bucket, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()

	stored, exists := f.buckets[name]
	if !exists {
		return fakeS3Bucket{}, false
	}
	bucket := *stored
	bucket.tags = maps.Clone(stored.tags)

	return bucket, true
}

// setBucketTags replaces the named bucket's tags without an S3 request, as a
// change made outside Terraform would.
func (f *fakeObjectStorage) setBucketTags(t *testing.T, name string, tags map[string]string) {
	t.Helper()

	f.mu.Lock()
	defer f.mu.Unlock()

	stored, exists := f.buckets[name]
	if !exists {
		t.Fatalf("bucket %q is missing from the fake", name)
	}
	stored.tags = maps.Clone(tags)
}

// setBucketPolicy replaces the named bucket's policy without an S3 request, as
// a change made outside Terraform would. An empty policy removes it.
func (f *fakeObjectStorage) setBucketPolicy(t *testing.T, name, policy string) {
	t.Helper()

	f.mu.Lock()
	defer f.mu.Unlock()

	stored, exists := f.buckets[name]
	if !exists {
		t.Fatalf("bucket %q is missing from the fake", name)
	}
	stored.policy = policy
}

// setBucketVersioning replaces the named bucket's versioning status without
// an S3 request, as a change made outside Terraform would. An empty status
// makes the bucket unversioned.
func (f *fakeObjectStorage) setBucketVersioning(t *testing.T, name, status string) {
	t.Helper()

	f.mu.Lock()
	defer f.mu.Unlock()

	stored, exists := f.buckets[name]
	if !exists {
		t.Fatalf("bucket %q is missing from the fake", name)
	}
	stored.versioning = status
}

// setBucketLifecycle replaces the named bucket's lifecycle configuration
// document without an S3 request, as a change made outside Terraform would.
// An empty document removes the configuration.
func (f *fakeObjectStorage) setBucketLifecycle(t *testing.T, name, document string) {
	t.Helper()

	f.mu.Lock()
	defer f.mu.Unlock()

	stored, exists := f.buckets[name]
	if !exists {
		t.Fatalf("bucket %q is missing from the fake", name)
	}
	stored.lifecycle = document
}

// addBucket stores a bucket without an S3 request, as one created outside
// Terraform would exist.
func (f *fakeObjectStorage) addBucket(t *testing.T, name, zone string, tags map[string]string) {
	t.Helper()

	f.mu.Lock()
	defer f.mu.Unlock()

	if _, exists := f.buckets[name]; exists {
		t.Fatalf("bucket %q already exists in the fake", name)
	}
	f.buckets[name] = &fakeS3Bucket{zone: zone, tags: maps.Clone(tags)}
}

// deleteBucket removes the named bucket without an S3 request, as a deletion
// outside Terraform would.
func (f *fakeObjectStorage) deleteBucket(t *testing.T, name string) {
	t.Helper()

	f.mu.Lock()
	defer f.mu.Unlock()

	if _, exists := f.buckets[name]; !exists {
		t.Fatalf("bucket %q is missing from the fake", name)
	}
	delete(f.buckets, name)
}

// count returns how many requests for operation the fake received.
func (f *fakeObjectStorage) count(operation string) int {
	n := 0
	for _, request := range f.requests() {
		if request.Operation == operation {
			n++
		}
	}

	return n
}

func (f *fakeObjectStorage) summary() string {
	counts := map[string]int{}
	for _, request := range f.requests() {
		counts[request.Operation]++
	}

	parts := make([]string, 0, len(counts))
	for _, operation := range slices.Sorted(maps.Keys(counts)) {
		parts = append(parts, fmt.Sprintf("%s=%d", operation, counts[operation]))
	}

	return strings.Join(parts, " ")
}

func (f *fakeObjectStorage) serveS3(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		http.Error(w, fmt.Sprintf("read S3 request body: %v", err), http.StatusInternalServerError)
		return
	}

	// Trim only the leading slash, so an object key made of slashes stays a
	// key. "/bucket" and "/bucket/" both address the bucket.
	bucket, key, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
	request := &fakeS3Request{Operation: s3Operation(r, bucket, key), Bucket: bucket, Body: string(body)}

	f.mu.Lock()
	defer f.mu.Unlock()

	f.log = append(f.log, request)
	recorder := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
	defer func() { request.Status, request.ErrorCode = recorder.status, recorder.errorCode }()

	if failures := f.failures[request.Operation]; len(failures) > 0 {
		f.failures[request.Operation] = failures[1:]
		writeS3Error(recorder, r, failures[0].status, failures[0].code, failures[0].message)
		return
	}

	f.handle(recorder, r, request)
}

// handle applies request to the stored state. The caller holds f.mu.
func (f *fakeObjectStorage) handle(w http.ResponseWriter, r *http.Request, request *fakeS3Request) {
	// Reject unsupported operations before any state check, so a missing
	// bucket can't turn an unimplemented read into a NoSuchBucket that the
	// provider would accept as remote deletion.
	if !implementedS3Operations[request.Operation] {
		writeNotImplemented(w, r)
		return
	}

	if request.Operation == opListBuckets {
		f.writeListBuckets(w)
		return
	}

	if request.Operation == opCreateBucket {
		// As S3 does outside us-east-1, reject a second create and keep the
		// stored bucket, so a repeated create can't reset its state.
		if _, exists := f.buckets[request.Bucket]; exists {
			writeS3Error(w, r, http.StatusConflict, "BucketAlreadyOwnedByYou", "Your previous request to create the named bucket succeeded and you already own it")
			return
		}
		zone := f.zone
		if request.Body != "" {
			var configuration struct {
				LocationConstraint string `xml:"LocationConstraint"`
			}
			if err := xml.Unmarshal([]byte(request.Body), &configuration); err != nil || configuration.LocationConstraint == "" {
				writeS3Error(w, r, http.StatusBadRequest, "MalformedXML", "Expected a bucket location constraint")
				return
			}
			zone = configuration.LocationConstraint
		}
		f.buckets[request.Bucket] = &fakeS3Bucket{zone: zone}
		w.Header().Set("Location", "/"+request.Bucket)
		w.WriteHeader(http.StatusOK)
		return
	}

	stored, exists := f.buckets[request.Bucket]
	if !exists {
		writeS3Error(w, r, http.StatusNotFound, "NoSuchBucket", "The specified bucket does not exist")
		return
	}

	switch request.Operation {
	case opHeadBucket:
		w.Header().Set("x-amz-bucket-region", stored.zone)
		w.WriteHeader(http.StatusOK)

	case opDeleteBucket:
		delete(f.buckets, request.Bucket)
		w.WriteHeader(http.StatusNoContent)

	case opGetBucketLocation:
		writeXML(w, fmt.Sprintf(`<LocationConstraint xmlns="http://s3.amazonaws.com/doc/2006-03-01/">%s</LocationConstraint>`, stored.zone))

	case opPutBucketTagging:
		// PutBucketTagging replaces the whole tag set.
		var tagging s3Tagging
		if err := xml.Unmarshal([]byte(request.Body), &tagging); err != nil {
			writeMalformedXML(w, r)
			return
		}
		tags := make(map[string]string, len(tagging.TagSet.Tags))
		for _, tag := range tagging.TagSet.Tags {
			tags[tag.Key] = tag.Value
		}
		stored.tags = tags
		w.WriteHeader(http.StatusNoContent)

	case opGetBucketTagging:
		// A bucket without tags answers 200 with an empty tag set, not
		// NoSuchTagSet as AWS S3 does. This matches the CoreWeave S3 server
		// (GetBucketTagging in coreweave/storage), which has no error for a
		// missing tag set and returns tags sorted by key.
		tagging := s3Tagging{}
		for _, key := range slices.Sorted(maps.Keys(stored.tags)) {
			tagging.TagSet.Tags = append(tagging.TagSet.Tags, s3Tag{Key: key, Value: stored.tags[key]})
		}
		body, err := xml.Marshal(tagging)
		if err != nil {
			http.Error(w, fmt.Sprintf("encode bucket tagging: %v", err), http.StatusInternalServerError)
			return
		}
		writeXML(w, string(body))

	case opDeleteBucketTagging:
		stored.tags = nil
		w.WriteHeader(http.StatusNoContent)

	case opPutBucketPolicy:
		stored.policy = request.Body
		w.WriteHeader(http.StatusNoContent)

	case opGetBucketPolicy:
		if stored.policy == "" {
			writeS3Error(w, r, http.StatusNotFound, "NoSuchBucketPolicy", "The bucket policy does not exist")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, stored.policy)

	case opDeleteBucketPolicy:
		stored.policy = ""
		w.WriteHeader(http.StatusNoContent)

	case opPutBucketVersioning:
		// Store only a status S3 accepts, so a provider that sends anything
		// else fails here instead of passing as Enabled.
		var configuration struct {
			Status string `xml:"Status"`
		}
		if err := xml.Unmarshal([]byte(request.Body), &configuration); err != nil ||
			(configuration.Status != "Enabled" && configuration.Status != "Suspended") {
			writeMalformedXML(w, r)
			return
		}
		stored.versioning = configuration.Status
		w.WriteHeader(http.StatusOK)

	case opGetBucketVersioning:
		status := ""
		if stored.versioning != "" {
			status = fmt.Sprintf("<Status>%s</Status>", stored.versioning)
		}
		writeXML(w, fmt.Sprintf(`<VersioningConfiguration xmlns="http://s3.amazonaws.com/doc/2006-03-01/">%s</VersioningConfiguration>`, status))

	case opPutBucketLifecycleConfiguration:
		// PutBucketLifecycleConfiguration replaces the whole configuration.
		// Store only a document with at least one rule, as S3 requires.
		var configuration struct {
			XMLName xml.Name   `xml:"LifecycleConfiguration"`
			Rules   []struct{} `xml:"Rule"`
		}
		if err := xml.Unmarshal([]byte(request.Body), &configuration); err != nil || len(configuration.Rules) == 0 {
			writeMalformedXML(w, r)
			return
		}
		stored.lifecycle = request.Body
		w.WriteHeader(http.StatusOK)

	case opGetBucketLifecycleConfiguration:
		// The rules are served as they were sent, in the same order. This
		// matches the CoreWeave S3 server (GetBucketLifecycleConfiguration
		// in coreweave/storage), which returns the rules it stored.
		if stored.lifecycle == "" {
			writeS3Error(w, r, http.StatusNotFound, "NoSuchLifecycleConfiguration", "The lifecycle configuration does not exist")
			return
		}
		writeXML(w, stored.lifecycle)

	case opDeleteBucketLifecycle:
		stored.lifecycle = ""
		w.WriteHeader(http.StatusNoContent)

	default:
		writeNotImplemented(w, r)
	}
}

func writeMalformedXML(w http.ResponseWriter, r *http.Request) {
	writeS3Error(w, r, http.StatusBadRequest, "MalformedXML", "The XML you provided was not well-formed or did not validate against our published schema")
}

func writeNotImplemented(w http.ResponseWriter, r *http.Request) {
	http.Error(w, fmt.Sprintf("fake S3 does not implement %s %s", r.Method, r.URL.RequestURI()), http.StatusNotImplemented)
}

// writeListBuckets lists every stored bucket. The caller holds f.mu.
func (f *fakeObjectStorage) writeListBuckets(w http.ResponseWriter) {
	var buckets strings.Builder
	for _, name := range slices.Sorted(maps.Keys(f.buckets)) {
		fmt.Fprintf(&buckets, "<Bucket><Name>%s</Name></Bucket>", name)
	}

	writeXML(w, fmt.Sprintf(`<ListAllMyBucketsResult xmlns="http://s3.amazonaws.com/doc/2006-03-01/"><Buckets>%s</Buckets></ListAllMyBucketsResult>`, buckets.String()))
}

// s3Operation names the S3 operation a request performs, or describes the
// request when the fake doesn't implement it. Object requests, which name a
// key after the bucket, are never implemented.
func s3Operation(r *http.Request, bucket, key string) string {
	query := r.URL.Query()

	if key != "" {
		return r.Method + " " + r.URL.RequestURI()
	}

	if bucket == "" {
		if r.Method == http.MethodGet {
			return opListBuckets
		}
		return r.Method + " " + r.URL.RequestURI()
	}

	for _, subresource := range []struct {
		query string
		name  string
		// deleteOperation names the delete operation when S3 doesn't name
		// it "Delete" + name.
		deleteOperation string
	}{
		{query: queryLocation, name: "BucketLocation"},
		{query: queryTagging, name: "BucketTagging"},
		{query: queryPolicy, name: "BucketPolicy"},
		{query: queryVersioning, name: "BucketVersioning"},
		{query: queryLifecycle, name: "BucketLifecycleConfiguration", deleteOperation: opDeleteBucketLifecycle},
	} {
		if !query.Has(subresource.query) {
			continue
		}
		switch r.Method {
		case http.MethodGet:
			return "Get" + subresource.name
		case http.MethodPut:
			return "Put" + subresource.name
		case http.MethodDelete:
			if subresource.deleteOperation != "" {
				return subresource.deleteOperation
			}
			return "Delete" + subresource.name
		}
		return r.Method + " " + r.URL.RequestURI()
	}

	if len(query) == 0 {
		switch r.Method {
		case http.MethodPut:
			return opCreateBucket
		case http.MethodHead:
			return opHeadBucket
		case http.MethodDelete:
			return opDeleteBucket
		}
	}

	return r.Method + " " + r.URL.RequestURI()
}

func writeXML(w http.ResponseWriter, body string) {
	w.Header().Set("Content-Type", "application/xml")
	_, _ = io.WriteString(w, body)
}

// writeS3Error writes an S3 error response. HEAD responses carry no body, as
// in S3.
func writeS3Error(w http.ResponseWriter, r *http.Request, status int, code, message string) {
	w.Header().Set("x-amz-request-id", "fake-s3-request")
	if r.Method == http.MethodHead {
		w.WriteHeader(status)
		return
	}

	if recorder, ok := w.(*statusRecorder); ok {
		recorder.errorCode = code
	}
	w.Header().Set("Content-Type", "application/xml")
	w.WriteHeader(status)
	_, _ = fmt.Fprintf(w, `<Error><Code>%s</Code><Message>%s</Message><RequestId>fake-s3-request</RequestId></Error>`, code, message)
}

type statusRecorder struct {
	http.ResponseWriter
	status int
	// errorCode is the S3 error code writeS3Error wrote in the body, if
	// any.
	errorCode string
}

func (r *statusRecorder) WriteHeader(status int) {
	r.status = status
	r.ResponseWriter.WriteHeader(status)
}
