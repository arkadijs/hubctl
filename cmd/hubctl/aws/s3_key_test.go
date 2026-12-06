// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package aws

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	awsaws "github.com/aws/aws-sdk-go-v2/aws"
	awss3 "github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeS3 is a minimal path-style S3: it stores objects under the exact key the client put on the
// wire (everything after `/<bucket>/`), so a leading-slash key is distinguishable from a normal one.
type fakeS3 struct {
	mu      sync.Mutex
	bucket  string
	objects map[string][]byte
	reqs    []string // "METHOD raw-path"
	failPut string   // object key whose PUT answers 500
	failDel string   // object key whose DELETE answers 403
}

func newFakeS3(t *testing.T, bucket string) *fakeS3 {
	t.Helper()
	f := &fakeS3{bucket: bucket, objects: map[string][]byte{}}
	// a bare handler (no ServeMux) so double slashes in the path are not cleaned or redirected
	srv := httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(srv.Close)

	// reset package caches: each test has its own endpoint
	bucketRegion = make(map[string]string)
	regionS3 = make(map[string]*awss3.Client)
	configCache = make(map[string]awsaws.Config)
	resetLegacyWarnings()

	home := t.TempDir()
	t.Setenv("HOME", home)
	require.NoError(t, os.WriteFile(home+"/config", []byte("[default]\nregion = us-east-1\n"), 0o600))
	require.NoError(t, os.WriteFile(home+"/credentials", []byte("[default]\naws_access_key_id = test\naws_secret_access_key = test\n"), 0o600))
	t.Setenv("AWS_CONFIG_FILE", home+"/config")
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", home+"/credentials")
	t.Setenv("AWS_ACCESS_KEY_ID", "test")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "test")
	t.Setenv("AWS_REGION", "us-east-1")
	t.Setenv("AWS_EC2_METADATA_DISABLED", "true")
	t.Setenv("AWS_ENDPOINT_URL_S3", srv.URL) // 127.0.0.1 endpoint => path-style addressing
	t.Setenv("AWS_REQUEST_CHECKSUM_CALCULATION", "when_required")
	t.Setenv("AWS_RESPONSE_CHECKSUM_VALIDATION", "when_required")
	return f
}

func (f *fakeS3) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reqs = append(f.reqs, r.Method+" "+r.URL.EscapedPath())
	prefix := "/" + f.bucket
	switch {
	case r.URL.Path == prefix && r.URL.Query().Has("location"):
		_, _ = io.WriteString(w, `<?xml version="1.0" encoding="UTF-8"?><LocationConstraint xmlns="http://s3.amazonaws.com/doc/2006-03-01/"></LocationConstraint>`)
	case strings.HasPrefix(r.URL.Path, prefix+"/"):
		key := strings.TrimPrefix(r.URL.Path, prefix+"/")
		switch r.Method {
		case http.MethodPut:
			if f.failPut != "" && key == f.failPut {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			body, _ := io.ReadAll(r.Body)
			f.objects[key] = body
			w.WriteHeader(http.StatusOK)
		case http.MethodDelete:
			if f.failDel != "" && key == f.failDel {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			delete(f.objects, key)
			w.WriteHeader(http.StatusNoContent)
		case http.MethodHead, http.MethodGet:
			body, ok := f.objects[key]
			if !ok {
				w.Header().Set("Content-Type", "application/xml")
				w.WriteHeader(http.StatusNotFound)
				if r.Method == http.MethodGet {
					_, _ = io.WriteString(w, `<Error><Code>NoSuchKey</Code><Message>missing</Message></Error>`)
				}
				return
			}
			w.Header().Set("Content-Length", strconv.Itoa(len(body)))
			w.Header().Set("Last-Modified", time.Unix(1700000000, 0).UTC().Format(http.TimeFormat))
			if r.Method == http.MethodGet {
				_, _ = w.Write(body)
			}
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func (f *fakeS3) keys() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]string, 0, len(f.objects))
	for k := range f.objects {
		out = append(out, k)
	}
	return out
}

func (f *fakeS3) get(key string) []byte {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.objects[key]
}

func (f *fakeS3) seed(key, body string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.objects[key] = []byte(body)
}

func TestWriteS3UsesNormalizedKey(t *testing.T) {
	f := newFakeS3(t, "bkt")
	require.NoError(t, WriteS3("s3://bkt/dir/hub.state", []byte("v2")))
	assert.Equal(t, []string{"dir/hub.state"}, f.keys(), "object key must not carry a leading slash")
	got, err := ReadS3("s3://bkt/dir/hub.state")
	require.NoError(t, err)
	assert.Equal(t, "v2", string(got))
}

func TestReadAndStatS3FallBackToLegacyKey(t *testing.T) {
	f := newFakeS3(t, "bkt")
	f.seed("/dir/hub.state", "old-object") // written by earlier hub/hubctl versions

	got, err := ReadS3("s3://bkt/dir/hub.state")
	require.NoError(t, err)
	assert.Equal(t, "old-object", string(got))

	size, mod, err := StatS3("s3://bkt/dir/hub.state")
	require.NoError(t, err)
	assert.EqualValues(t, len("old-object"), size)
	assert.False(t, mod.IsZero())

	// the next write migrates: normalized object created, legacy one removed
	require.NoError(t, WriteS3("s3://bkt/dir/hub.state", []byte("new-object")))
	assert.Equal(t, []string{"dir/hub.state"}, f.keys())
	got, err = ReadS3("s3://bkt/dir/hub.state")
	require.NoError(t, err)
	assert.Equal(t, "new-object", string(got))
}

func TestWriteS3WithoutLegacyObjectWritesOnlyNormalizedKey(t *testing.T) {
	f := newFakeS3(t, "bkt")
	require.NoError(t, WriteS3("s3://bkt/dir/hub.state", []byte("one")))
	require.NoError(t, WriteS3("s3://bkt/dir/hub.state", []byte("two")))
	assert.Equal(t, []string{"dir/hub.state"}, f.keys())
}

func TestWriteS3WritesBeforeDeletingLegacy(t *testing.T) {
	f := newFakeS3(t, "bkt")
	f.seed("/dir/hub.state", "old")
	f.failPut = "dir/hub.state"
	require.Error(t, WriteS3("s3://bkt/dir/hub.state", []byte("new")))
	assert.Equal(t, []string{"/dir/hub.state"}, f.keys(), "legacy object must survive a failed normalized write")
	assert.Equal(t, "old", string(f.get("/dir/hub.state")))
}

func TestWriteS3LegacyDeleteFailureIsAWarningNotAnError(t *testing.T) {
	f := newFakeS3(t, "bkt")
	f.seed("/dir/hub.state", "old")
	f.failDel = "/dir/hub.state"
	require.NoError(t, WriteS3("s3://bkt/dir/hub.state", []byte("new")), "primary write succeeded")
	assert.Equal(t, "new", string(f.get("dir/hub.state")))
	got, err := ReadS3("s3://bkt/dir/hub.state")
	require.NoError(t, err)
	assert.Equal(t, "new", string(got), "normalized key wins over the leftover legacy object")
}

func TestStatS3LockFilesFoundUnderEitherKey(t *testing.T) {
	for name, key := range map[string]string{
		"aws-cli style (normalized)": "dir/hub.state.lock",
		"legacy hubctl style":        "/dir/hub.state.lock",
	} {
		t.Run(name, func(t *testing.T) {
			f := newFakeS3(t, "bkt")
			_, _, err := StatS3("s3://bkt/dir/hub.state.lock")
			assert.ErrorIs(t, err, os.ErrNotExist)
			f.seed(key, "")
			_, _, err = StatS3("s3://bkt/dir/hub.state.lock")
			assert.NoError(t, err)
		})
	}
}

func TestS3MissingObjectIsNotFoundBothWays(t *testing.T) {
	newFakeS3(t, "bkt")
	_, _, err := StatS3("s3://bkt/nothing/here")
	assert.ErrorIs(t, err, os.ErrNotExist)
	_, err = ReadS3("s3://bkt/nothing/here")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "NoSuchKey")
}

func TestS3KeyHelpers(t *testing.T) {
	assert.Equal(t, "dir/x", s3Key("/dir/x"))
	assert.Equal(t, "/dir/x", s3Key("//dir/x"), "exactly one leading slash is stripped: s3://b//dir/x addresses the legacy key")
	assert.Equal(t, "x", s3Key("x"))
	assert.Equal(t, "", s3Key("/"))
	assert.Equal(t, "", s3Key(""))
	assert.Equal(t, "/dir/x", legacyKey("dir/x"))
}

func TestS3PathWithoutKeyIsRejected(t *testing.T) {
	newFakeS3(t, "bkt")
	assert.Error(t, WriteS3("s3://bkt", []byte("x")))
	assert.Error(t, WriteS3("s3://bkt/", []byte("x")))
	_, err := ReadS3("s3://bkt/")
	assert.Error(t, err)
}

// Documents why the legacy fallback exists: given the URL path as the key (what earlier versions
// did), the SDK sends it verbatim, so the object lands under a key with a leading slash and the
// request path carries a double slash.
func TestSDKStoresLeadingSlashKeyVerbatim(t *testing.T) {
	f := newFakeS3(t, "bkt")
	s3, err := awsBucketS3("bkt")
	require.NoError(t, err)
	key := "/dir/hub.state" // url.Parse("s3://bkt/dir/hub.state").Path
	_, err = s3.PutObject(t.Context(), &awss3.PutObjectInput{Bucket: awsaws.String("bkt"), Key: &key, Body: strings.NewReader("x")})
	require.NoError(t, err)
	assert.Equal(t, []string{"/dir/hub.state"}, f.keys())
	assert.Contains(t, f.reqs, "PUT /bkt//dir/hub.state")
}
