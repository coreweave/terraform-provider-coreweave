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
}

// S3 subresource query keys that select a bucket subresource.
const (
	queryLocation   = "location"
	queryTagging    = "tagging"
	queryPolicy     = "policy"
	queryVersioning = "versioning"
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

// CreateAccessKeyFromJWT issues the dummy S3 credentials the provider uses to
// sign requests to the fake.
func (f *fakeObjectStorage) CreateAccessKeyFromJWT(
	_ context.Context,
	_ *cwobjectv1.CreateAccessKeyFromJWTRequest,
) (*cwobjectv1.CreateAccessKeyFromJWTResponse, error) {
	return &cwobjectv1.CreateAccessKeyFromJWTResponse{
		AccessKeyId: "test-access-key",
		SecretKey:   "test-secret-key",
		Expiry:      timestamppb.New(time.Now().Add(time.Hour)),
	}, nil
}

// failNext makes the next times requests for operation fail with an S3 error.
// Failed requests are still recorded and don't change stored state.
func (f *fakeObjectStorage) failNext(operation string, times int, status int, code, message string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	for range times {
		f.failures[operation] = append(f.failures[operation], fakeS3Error{status: status, code: code, message: message})
	}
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
	defer func() { request.Status = recorder.status }()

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
	}{
		{queryLocation, "BucketLocation"},
		{queryTagging, "BucketTagging"},
		{queryPolicy, "BucketPolicy"},
		{queryVersioning, "BucketVersioning"},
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

	w.Header().Set("Content-Type", "application/xml")
	w.WriteHeader(status)
	_, _ = fmt.Fprintf(w, `<Error><Code>%s</Code><Message>%s</Message><RequestId>fake-s3-request</RequestId></Error>`, code, message)
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (r *statusRecorder) WriteHeader(status int) {
	r.status = status
	r.ResponseWriter.WriteHeader(status)
}

func TestFakeObjectStorageRejectsUnsupportedOperationsFirst(t *testing.T) {
	fake := newFakeObjectStorage(t, "US-EAST-04A")

	for path, want := range map[string]int{
		// An unsupported operation must not look like a missing bucket.
		"/missing-bucket?inventory&id=x": http.StatusNotImplemented,
		// A supported operation on a missing bucket reports NoSuchBucket.
		"/missing-bucket?policy": http.StatusNotFound,
	} {
		response, err := http.Get(fake.URL + path)
		if err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
		_ = response.Body.Close()
		if response.StatusCode != want {
			t.Errorf("GET %s status = %d, want %d", path, response.StatusCode, want)
		}
	}

	// An object write must not create a bucket named after the object path.
	request, err := http.NewRequestWithContext(t.Context(), http.MethodPut, fake.URL+"/bucket/key", strings.NewReader("data"))
	if err != nil {
		t.Fatalf("build object PUT: %v", err)
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatalf("PUT /bucket/key: %v", err)
	}
	_ = response.Body.Close()
	if response.StatusCode != http.StatusNotImplemented {
		t.Errorf("PUT /bucket/key status = %d, want %d", response.StatusCode, http.StatusNotImplemented)
	}
	if got := fake.count(opCreateBucket); got != 0 {
		t.Errorf("CreateBucket requests = %d after an object write, want 0", got)
	}

	// An object key made only of slashes is still an object write, whether
	// the client escapes the slash or sends it as it is.
	for _, path := range []string{"/bucket/%2F", "/bucket//", "/bucket///"} {
		if got := fakeS3Status(t, fake, http.MethodPut, path, "data"); got != http.StatusNotImplemented {
			t.Errorf("PUT %s status = %d, want %d", path, got, http.StatusNotImplemented)
		}
	}
	if got := fake.count(opCreateBucket); got != 0 {
		t.Errorf("CreateBucket requests = %d after slash-only object writes, want 0", got)
	}
}

func TestFakeObjectStorageRejectsDuplicateBucketCreation(t *testing.T) {
	fake := newFakeObjectStorage(t, "US-EAST-04A")

	// A trailing slash still addresses the bucket.
	if got := fakeS3Status(t, fake, http.MethodPut, "/bucket/", ""); got != http.StatusOK {
		t.Fatalf("first CreateBucket status = %d, want %d", got, http.StatusOK)
	}
	if got := fakeS3Status(t, fake, http.MethodPut, "/bucket?policy", `{"Version":"2012-10-17"}`); got != http.StatusNoContent {
		t.Fatalf("PutBucketPolicy status = %d, want %d", got, http.StatusNoContent)
	}

	if got := fakeS3Status(t, fake, http.MethodPut, "/bucket", ""); got != http.StatusConflict {
		t.Errorf("second CreateBucket status = %d, want %d", got, http.StatusConflict)
	}
	// The rejected create must leave the stored policy in place.
	if got := fakeS3Status(t, fake, http.MethodGet, "/bucket?policy", ""); got != http.StatusOK {
		t.Errorf("GetBucketPolicy status after a duplicate create = %d, want %d", got, http.StatusOK)
	}
}

func TestFakeObjectStorageRejectsInvalidVersioningStatus(t *testing.T) {
	fake := newFakeObjectStorage(t, "US-EAST-04A")

	versioning := func(status string) string {
		return fmt.Sprintf(`<VersioningConfiguration xmlns="http://s3.amazonaws.com/doc/2006-03-01/"><Status>%s</Status></VersioningConfiguration>`, status)
	}

	if got := fakeS3Status(t, fake, http.MethodPut, "/bucket", ""); got != http.StatusOK {
		t.Fatalf("CreateBucket status = %d, want %d", got, http.StatusOK)
	}
	if got := fakeS3Status(t, fake, http.MethodPut, "/bucket?versioning", versioning("Suspended")); got != http.StatusOK {
		t.Fatalf("PutBucketVersioning(Suspended) status = %d, want %d", got, http.StatusOK)
	}

	for name, body := range map[string]string{
		"unknown status": versioning("Typo"),
		"missing status": `<VersioningConfiguration xmlns="http://s3.amazonaws.com/doc/2006-03-01/"></VersioningConfiguration>`,
		"malformed XML":  "<VersioningConfiguration>",
	} {
		if got := fakeS3Status(t, fake, http.MethodPut, "/bucket?versioning", body); got != http.StatusBadRequest {
			t.Errorf("PutBucketVersioning with %s: status = %d, want %d", name, got, http.StatusBadRequest)
		}
	}

	// The rejected writes must leave the stored status in place.
	status, body := fakeS3Response(t, fake, http.MethodGet, "/bucket?versioning", "")
	if status != http.StatusOK || !strings.Contains(body, "<Status>Suspended</Status>") {
		t.Errorf("GetBucketVersioning after rejected writes = %d %q, want %d with status Suspended", status, body, http.StatusOK)
	}
}

func TestFakeObjectStorageStoresBucketZoneAndTags(t *testing.T) {
	fake := newFakeObjectStorage(t, "US-EAST-04A")

	const (
		requestedZone = "US-WEST-01A"
		location      = `<CreateBucketConfiguration xmlns="http://s3.amazonaws.com/doc/2006-03-01/"><LocationConstraint>` + requestedZone + `</LocationConstraint></CreateBucketConfiguration>`
		firstTags     = `<Tagging xmlns="http://s3.amazonaws.com/doc/2006-03-01/"><TagSet><Tag><Key>team</Key><Value>a&amp;b</Value></Tag><Tag><Key>env</Key><Value>test</Value></Tag></TagSet></Tagging>`
		secondTags    = `<Tagging xmlns="http://s3.amazonaws.com/doc/2006-03-01/"><TagSet><Tag><Key>env</Key><Value>prod</Value></Tag></TagSet></Tagging>`
	)

	if got := fakeS3Status(t, fake, http.MethodPut, "/bucket", location); got != http.StatusOK {
		t.Fatalf("CreateBucket status = %d, want %d", got, http.StatusOK)
	}
	// The location read returns the requested zone, not the fake's default.
	if status, body := fakeS3Response(t, fake, http.MethodGet, "/bucket?location", ""); status != http.StatusOK || !strings.Contains(body, ">"+requestedZone+"<") {
		t.Errorf("GetBucketLocation = %d %q, want %d with zone %s", status, body, http.StatusOK, requestedZone)
	}

	// A bucket without tags answers with an empty tag set.
	const emptyTagSet = `<TagSet></TagSet>`
	if status, body := fakeS3Response(t, fake, http.MethodGet, "/bucket?tagging", ""); status != http.StatusOK || !strings.Contains(body, emptyTagSet) {
		t.Errorf("GetBucketTagging before tagging = %d %q, want %d containing %q", status, body, http.StatusOK, emptyTagSet)
	}

	if got := fakeS3Status(t, fake, http.MethodPut, "/bucket?tagging", firstTags); got != http.StatusNoContent {
		t.Fatalf("PutBucketTagging status = %d, want %d", got, http.StatusNoContent)
	}
	// Tags come back sorted by key, with XML escaping intact.
	wantBody := `<TagSet><Tag><Key>env</Key><Value>test</Value></Tag><Tag><Key>team</Key><Value>a&amp;b</Value></Tag></TagSet>`
	if status, body := fakeS3Response(t, fake, http.MethodGet, "/bucket?tagging", ""); status != http.StatusOK || !strings.Contains(body, wantBody) {
		t.Errorf("GetBucketTagging = %d %q, want %d containing %q", status, body, http.StatusOK, wantBody)
	}

	// A malformed write is rejected and keeps the stored tags.
	if got := fakeS3Status(t, fake, http.MethodPut, "/bucket?tagging", "<Tagging>"); got != http.StatusBadRequest {
		t.Errorf("PutBucketTagging with malformed XML: status = %d, want %d", got, http.StatusBadRequest)
	}
	if stored, _ := fake.bucket("bucket"); len(stored.tags) != 2 {
		t.Errorf("stored tags after a rejected write = %v, want the 2 tags written before", stored.tags)
	}
	// A second write replaces the whole tag set.
	if got := fakeS3Status(t, fake, http.MethodPut, "/bucket?tagging", secondTags); got != http.StatusNoContent {
		t.Fatalf("second PutBucketTagging status = %d, want %d", got, http.StatusNoContent)
	}

	stored, exists := fake.bucket("bucket")
	if !exists {
		t.Fatal("bucket is missing from the fake")
	}
	if stored.zone != requestedZone {
		t.Errorf("stored zone = %q, want %q", stored.zone, requestedZone)
	}
	if want := map[string]string{"env": "prod"}; !maps.Equal(stored.tags, want) {
		t.Errorf("stored tags = %v, want %v", stored.tags, want)
	}

	// Deleting the tags leaves an empty tag set.
	if got := fakeS3Status(t, fake, http.MethodDelete, "/bucket?tagging", ""); got != http.StatusNoContent {
		t.Fatalf("DeleteBucketTagging status = %d, want %d", got, http.StatusNoContent)
	}
	if status, body := fakeS3Response(t, fake, http.MethodGet, "/bucket?tagging", ""); status != http.StatusOK || !strings.Contains(body, emptyTagSet) {
		t.Errorf("GetBucketTagging after deleting tags = %d %q, want %d containing %q", status, body, http.StatusOK, emptyTagSet)
	}

	// A change made outside S3 requests replaces the stored tags.
	fake.setBucketTags(t, "bucket", map[string]string{"drift": "yes"})
	if stored, _ := fake.bucket("bucket"); !maps.Equal(stored.tags, map[string]string{"drift": "yes"}) {
		t.Errorf("stored tags after setBucketTags = %v, want drift=yes", stored.tags)
	}
}

func TestFakeObjectStorageChangesBucketsOutsideS3(t *testing.T) {
	fake := newFakeObjectStorage(t, "US-EAST-04A")

	// A bucket added outside S3 requests serves its own zone and tags.
	fake.addBucket(t, "bucket", "US-WEST-01A", map[string]string{"creator": "someone-else"})
	if status, body := fakeS3Response(t, fake, http.MethodGet, "/bucket?location", ""); status != http.StatusOK || !strings.Contains(body, ">US-WEST-01A<") {
		t.Errorf("GetBucketLocation = %d %q, want %d with zone US-WEST-01A", status, body, http.StatusOK)
	}
	if status, body := fakeS3Response(t, fake, http.MethodGet, "/bucket?tagging", ""); status != http.StatusOK || !strings.Contains(body, "<Key>creator</Key><Value>someone-else</Value>") {
		t.Errorf("GetBucketTagging = %d %q, want %d with the creator tag", status, body, http.StatusOK)
	}

	// A policy set outside S3 requests is served as stored, and an empty
	// policy removes it.
	fake.setBucketPolicy(t, "bucket", `{"Version":"2012-10-17","Statement":[]}`)
	if status, body := fakeS3Response(t, fake, http.MethodGet, "/bucket?policy", ""); status != http.StatusOK || body != `{"Version":"2012-10-17","Statement":[]}` {
		t.Errorf("GetBucketPolicy = %d %q, want %d with the stored policy", status, body, http.StatusOK)
	}
	fake.setBucketPolicy(t, "bucket", "")
	if got := fakeS3Status(t, fake, http.MethodGet, "/bucket?policy", ""); got != http.StatusNotFound {
		t.Errorf("GetBucketPolicy after removing the policy = %d, want %d", got, http.StatusNotFound)
	}

	// A bucket deleted outside S3 requests no longer exists.
	fake.deleteBucket(t, "bucket")
	if got := fakeS3Status(t, fake, http.MethodHead, "/bucket", ""); got != http.StatusNotFound {
		t.Errorf("HeadBucket after deleteBucket = %d, want %d", got, http.StatusNotFound)
	}
	if got := fakeS3Status(t, fake, http.MethodGet, "/bucket?location", ""); got != http.StatusNotFound {
		t.Errorf("GetBucketLocation after deleteBucket = %d, want %d", got, http.StatusNotFound)
	}
}

// fakeS3Status sends one unsigned request to the fake and returns its status.
func fakeS3Status(t *testing.T, fake *fakeObjectStorage, method, path, body string) int {
	t.Helper()

	status, _ := fakeS3Response(t, fake, method, path, body)

	return status
}

// fakeS3Response sends one unsigned request to the fake and returns its status
// and body.
func fakeS3Response(t *testing.T, fake *fakeObjectStorage, method, path, body string) (int, string) {
	t.Helper()

	request, err := http.NewRequestWithContext(t.Context(), method, fake.URL+path, strings.NewReader(body))
	if err != nil {
		t.Fatalf("build %s %s: %v", method, path, err)
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer func() { _ = response.Body.Close() }()

	responseBody, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatalf("read %s %s response: %v", method, path, err)
	}

	return response.StatusCode, string(responseBody)
}
