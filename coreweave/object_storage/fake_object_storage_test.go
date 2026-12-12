package objectstorage_test

import (
	"context"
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
	"google.golang.org/protobuf/types/known/timestamppb"
)

// localTestPollInterval replaces production polling intervals in Terraform
// tests that run against fakeObjectStorage.
const localTestPollInterval = 10 * time.Millisecond

// S3 operation names recorded by fakeObjectStorage.
const (
	opListBuckets         = "ListBuckets"
	opCreateBucket        = "CreateBucket"
	opHeadBucket          = "HeadBucket"
	opDeleteBucket        = "DeleteBucket"
	opGetBucketLocation   = "GetBucketLocation"
	opGetBucketTagging    = "GetBucketTagging"
	opPutBucketPolicy     = "PutBucketPolicy"
	opGetBucketPolicy     = "GetBucketPolicy"
	opDeleteBucketPolicy  = "DeleteBucketPolicy"
	opPutBucketVersioning = "PutBucketVersioning"
	opGetBucketVersioning = "GetBucketVersioning"
)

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
// It implements only the S3 operations listed above. Any other request fails
// with 501 Not Implemented and names the request, so a test that needs a new
// operation fails clearly until the operation is added here.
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
	policy     string
	versioning string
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

// newFakeObjectStorage starts a fake for buckets in zone and points the
// provider's API and S3 endpoints at it with a dummy token. Because it sets
// environment variables, the calling test must not run in parallel.
func newFakeObjectStorage(t *testing.T, zone string) *fakeObjectStorage {
	t.Helper()

	fake := &fakeObjectStorage{
		zone:     zone,
		buckets:  map[string]*fakeS3Bucket{},
		failures: map[string][]fakeS3Error{},
	}

	mux := http.NewServeMux()
	rpcServer := connect.NewServer()
	cwobjectv1connect.RegisterCWObjectHandler(rpcServer, fake)
	connecthttp.Mount(mux, rpcServer, connecthttp.WithReadMaxBytes(0))
	mux.HandleFunc("/", fake.serveS3)

	server := httptest.NewServer(mux)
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

	bucket := strings.Trim(r.URL.Path, "/")
	request := &fakeS3Request{Operation: s3Operation(r, bucket), Bucket: bucket, Body: string(body)}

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
	if request.Operation == opListBuckets {
		f.writeListBuckets(w)
		return
	}

	if request.Operation == opCreateBucket {
		f.buckets[request.Bucket] = &fakeS3Bucket{}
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
		w.Header().Set("x-amz-bucket-region", f.zone)
		w.WriteHeader(http.StatusOK)

	case opDeleteBucket:
		delete(f.buckets, request.Bucket)
		w.WriteHeader(http.StatusNoContent)

	case opGetBucketLocation:
		writeXML(w, fmt.Sprintf(`<LocationConstraint xmlns="http://s3.amazonaws.com/doc/2006-03-01/">%s</LocationConstraint>`, f.zone))

	case opGetBucketTagging:
		writeS3Error(w, r, http.StatusNotFound, "NoSuchTagSet", "The TagSet does not exist")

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
		if strings.Contains(request.Body, "<Status>Suspended</Status>") {
			stored.versioning = "Suspended"
		} else {
			stored.versioning = "Enabled"
		}
		w.WriteHeader(http.StatusOK)

	case opGetBucketVersioning:
		status := ""
		if stored.versioning != "" {
			status = fmt.Sprintf("<Status>%s</Status>", stored.versioning)
		}
		writeXML(w, fmt.Sprintf(`<VersioningConfiguration xmlns="http://s3.amazonaws.com/doc/2006-03-01/">%s</VersioningConfiguration>`, status))

	default:
		http.Error(w, fmt.Sprintf("fake S3 does not implement %s %s", r.Method, r.URL.RequestURI()), http.StatusNotImplemented)
	}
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
// request when the fake doesn't implement it.
func s3Operation(r *http.Request, bucket string) string {
	query := r.URL.Query()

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
