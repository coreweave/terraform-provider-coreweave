package objectstorage_test

import (
	"fmt"
	"io"
	"maps"
	"net/http"
	"strings"
	"testing"
)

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

func TestFakeObjectStorageStoresLifecycleConfiguration(t *testing.T) {
	const configuration = `<LifecycleConfiguration xmlns="http://s3.amazonaws.com/doc/2006-03-01/"><Rule><ID>first</ID><Status>Enabled</Status></Rule><Rule><ID>second</ID><Status>Disabled</Status></Rule></LifecycleConfiguration>`

	fake := newFakeObjectStorage(t, "US-EAST-04A")
	if got := fakeS3Status(t, fake, http.MethodPut, "/bucket", ""); got != http.StatusOK {
		t.Fatalf("CreateBucket status = %d, want %d", got, http.StatusOK)
	}

	// A bucket without a lifecycle configuration answers 404 with its own
	// error code, which the provider reads as a deleted configuration.
	if status, body := fakeS3Response(t, fake, http.MethodGet, "/bucket?lifecycle", ""); status != http.StatusNotFound || !strings.Contains(body, "<Code>NoSuchLifecycleConfiguration</Code>") {
		t.Errorf("GetBucketLifecycleConfiguration before a write = %d %q, want %d NoSuchLifecycleConfiguration", status, body, http.StatusNotFound)
	}

	if got := fakeS3Status(t, fake, http.MethodPut, "/bucket?lifecycle", configuration); got != http.StatusOK {
		t.Fatalf("PutBucketLifecycleConfiguration status = %d, want %d", got, http.StatusOK)
	}
	for name, body := range map[string]string{
		"no rules":      `<LifecycleConfiguration xmlns="http://s3.amazonaws.com/doc/2006-03-01/"></LifecycleConfiguration>`,
		"another root":  `<VersioningConfiguration xmlns="http://s3.amazonaws.com/doc/2006-03-01/"><Rule></Rule></VersioningConfiguration>`,
		"malformed XML": "<LifecycleConfiguration>",
	} {
		if got := fakeS3Status(t, fake, http.MethodPut, "/bucket?lifecycle", body); got != http.StatusBadRequest {
			t.Errorf("PutBucketLifecycleConfiguration with %s: status = %d, want %d", name, got, http.StatusBadRequest)
		}
	}

	// The rejected writes must leave the stored configuration in place,
	// and it is served as it was sent.
	if status, body := fakeS3Response(t, fake, http.MethodGet, "/bucket?lifecycle", ""); status != http.StatusOK || body != configuration {
		t.Errorf("GetBucketLifecycleConfiguration = %d %q, want %d with the stored configuration", status, body, http.StatusOK)
	}

	if got := fakeS3Status(t, fake, http.MethodDelete, "/bucket?lifecycle", ""); got != http.StatusNoContent {
		t.Errorf("DeleteBucketLifecycle status = %d, want %d", got, http.StatusNoContent)
	}
	if got := fakeS3Status(t, fake, http.MethodGet, "/bucket?lifecycle", ""); got != http.StatusNotFound {
		t.Errorf("GetBucketLifecycleConfiguration after the delete = %d, want %d", got, http.StatusNotFound)
	}
	if _, exists := fake.bucket("bucket"); !exists {
		t.Error("the bucket is missing after its lifecycle configuration was deleted")
	}

	want := []string{opCreateBucket, opGetBucketLifecycleConfiguration, opPutBucketLifecycleConfiguration}
	requests := fake.requests()
	if len(requests) < len(want) {
		t.Fatalf("recorded requests = %d, want at least %d", len(requests), len(want))
	}
	for i, request := range requests[:len(want)] {
		if request.Operation != want[i] {
			t.Errorf("request %d was recorded as %q, want %q", i, request.Operation, want[i])
		}
	}
	if got := fake.count(opDeleteBucketLifecycle); got != 1 {
		t.Errorf("DeleteBucketLifecycle requests = %d, want 1", got)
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

	// A bucket added outside S3 requests is unversioned, and a versioning
	// status set outside S3 requests is served as stored.
	if status, body := fakeS3Response(t, fake, http.MethodGet, "/bucket?versioning", ""); status != http.StatusOK || strings.Contains(body, "<Status>") {
		t.Errorf("GetBucketVersioning = %d %q, want %d with no status", status, body, http.StatusOK)
	}
	fake.setBucketVersioning(t, "bucket", "Enabled")
	if status, body := fakeS3Response(t, fake, http.MethodGet, "/bucket?versioning", ""); status != http.StatusOK || !strings.Contains(body, "<Status>Enabled</Status>") {
		t.Errorf("GetBucketVersioning = %d %q, want %d with status Enabled", status, body, http.StatusOK)
	}

	// A lifecycle configuration set outside S3 requests is served as
	// stored, and an empty document removes it.
	const lifecycle = `<LifecycleConfiguration xmlns="http://s3.amazonaws.com/doc/2006-03-01/"><Rule><ID>rule</ID><Status>Enabled</Status></Rule></LifecycleConfiguration>`
	fake.setBucketLifecycle(t, "bucket", lifecycle)
	if status, body := fakeS3Response(t, fake, http.MethodGet, "/bucket?lifecycle", ""); status != http.StatusOK || body != lifecycle {
		t.Errorf("GetBucketLifecycleConfiguration = %d %q, want %d with the stored configuration", status, body, http.StatusOK)
	}
	fake.setBucketLifecycle(t, "bucket", "")
	if got := fakeS3Status(t, fake, http.MethodGet, "/bucket?lifecycle", ""); got != http.StatusNotFound {
		t.Errorf("GetBucketLifecycleConfiguration after removing the configuration = %d, want %d", got, http.StatusNotFound)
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

func TestFakeObjectStorageRecordsErrorCodes(t *testing.T) {
	const absentBucket = "absent"

	fake := newFakeObjectStorage(t, "US-EAST-04A")
	if got := fakeS3Status(t, fake, http.MethodPut, "/demo", ""); got != http.StatusOK {
		t.Fatalf("CreateBucket status = %d, want %d", got, http.StatusOK)
	}

	// A missing policy and a missing bucket both answer 404. Only the
	// error code tells them apart, so the response must send it and the log
	// must record the same one.
	for i, test := range []struct {
		method, path string
		want         fakeS3Request
	}{
		{http.MethodGet, "/demo?policy", fakeS3Request{Operation: opGetBucketPolicy, Bucket: "demo", Status: http.StatusNotFound, ErrorCode: "NoSuchBucketPolicy"}},
		{http.MethodGet, "/" + absentBucket + "?policy", fakeS3Request{Operation: opGetBucketPolicy, Bucket: absentBucket, Status: http.StatusNotFound, ErrorCode: "NoSuchBucket"}},
		{http.MethodGet, "/demo?location", fakeS3Request{Operation: opGetBucketLocation, Bucket: "demo", Status: http.StatusOK}},
		// A failed HEAD response has no body, so the client gets no code
		// and the log records none.
		{http.MethodHead, "/" + absentBucket, fakeS3Request{Operation: opHeadBucket, Bucket: absentBucket, Status: http.StatusNotFound}},
	} {
		status, body := fakeS3Response(t, fake, test.method, test.path, "")
		if status != test.want.Status {
			t.Errorf("%s %s status = %d, want %d", test.method, test.path, status, test.want.Status)
		}
		// The response carries the wanted code, or no code at all.
		if test.want.ErrorCode == "" {
			if strings.Contains(body, "<Code>") {
				t.Errorf("%s %s response %q carries an error code, want none", test.method, test.path, body)
			}
		} else if sent := "<Code>" + test.want.ErrorCode + "</Code>"; !strings.Contains(body, sent) {
			t.Errorf("%s %s response %q doesn't contain %s", test.method, test.path, body, sent)
		}

		// The log holds the CreateBucket above and one entry for each
		// request sent so far, with this request last.
		requests := fake.requests()
		if len(requests) != i+2 {
			t.Fatalf("logged requests after %s %s = %d, want %d: %+v", test.method, test.path, len(requests), i+2, requests)
		}
		if got := requests[i+1]; got != test.want {
			t.Errorf("logged request for %s %s = %+v, want %+v", test.method, test.path, got, test.want)
		}
	}
}
