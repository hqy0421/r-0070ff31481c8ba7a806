package quay

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/hashicorp/go-retryablehttp"
	"github.com/sirupsen/logrus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jetstack/version-checker/pkg/api"
	leveledlogger "github.com/jetstack/version-checker/pkg/leveledlogrus"
)

// rewriteTransport sends every quay.io request to the local test server.
type rewriteTransport struct {
	target *url.URL
	base   http.RoundTripper
}

func (t *rewriteTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	clone := req.Clone(req.Context())
	clone.URL.Scheme = t.target.Scheme
	clone.URL.Host = t.target.Host
	clone.Host = t.target.Host
	return t.base.RoundTrip(clone)
}

func newTestPagerClient(t *testing.T, server *httptest.Server) *Client {
	t.Helper()

	target, err := url.Parse(server.URL)
	require.NoError(t, err)

	retry := retryablehttp.NewClient()
	// Keep retries out of the way so a dropped connection is reported promptly.
	retry.RetryMax = 0
	retry.Logger = &leveledlogger.Logger{Entry: logrus.NewEntry(logrus.New())}
	retry.HTTPClient.Transport = &rewriteTransport{target: target, base: server.Client().Transport}

	return &Client{Client: retry}
}

// TestPagerIncompleteSecondPage reproduces the reported scenario: the first
// page lists v1, and the connection drops while reading the second page.
func TestPagerIncompleteSecondPage(t *testing.T) {
	ctx := context.Background()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("page") == "2" {
			hj, ok := w.(http.Hijacker)
			require.True(t, ok)
			conn, _, err := hj.Hijack()
			require.NoError(t, err)
			_ = conn.Close()
			return
		}

		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(responseTag{
			HasAdditional: true,
			Tags: []responseTagItem{
				{
					Name:           "v1",
					ManifestDigest: "sha256:v1",
					LastModified:   time.Now().Format(time.RFC1123Z),
				},
			},
		})
	}))
	defer server.Close()

	client := newTestPagerClient(t, server)
	p := client.newPager("repo", "image")

	err := p.fetchTags(ctx)
	require.Error(t, err)
	assert.ErrorIs(t, err, api.ErrIncompleteTagList)

	incomplete, ok := api.IsIncompleteTagList(err)
	require.True(t, ok)
	require.Len(t, incomplete.Tags, 1)
	assert.Equal(t, "v1", incomplete.Tags[0].Tag)

	// Tags() surfaces the same confirmed set alongside the error.
	tags, err := client.Tags(ctx, "quay.io", "repo", "image")
	require.Error(t, err)
	assert.ErrorIs(t, err, api.ErrIncompleteTagList)
	require.Len(t, tags, 1)
	assert.Equal(t, "v1", tags[0].Tag)
}

// TestPagerCompleteDeduplicates ensures a complete listing is delivered as a
// deduplicated candidate set.
func TestPagerCompleteDeduplicates(t *testing.T) {
	ctx := context.Background()

	now := time.Now().Format(time.RFC1123Z)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		page := r.URL.Query().Get("page")
		w.WriteHeader(http.StatusOK)
		switch page {
		case "1":
			_ = json.NewEncoder(w).Encode(responseTag{
				HasAdditional: true,
				Tags:          []responseTagItem{{Name: "v1", ManifestDigest: "sha256:v1", LastModified: now}},
			})
		case "2":
			_ = json.NewEncoder(w).Encode(responseTag{
				HasAdditional: false,
				Tags: []responseTagItem{
					{Name: "v2", ManifestDigest: "sha256:v2", LastModified: now},
					{Name: "v1", ManifestDigest: "sha256:v1", LastModified: now},
				},
			})
		default:
			_ = json.NewEncoder(w).Encode(responseTag{})
		}
	}))
	defer server.Close()

	client := newTestPagerClient(t, server)

	tags, err := client.Tags(ctx, "quay.io", "repo", "image")
	require.NoError(t, err)
	require.Len(t, tags, 2)

	names := []string{tags[0].Tag, tags[1].Tag}
	assert.ElementsMatch(t, []string{"v1", "v2"}, names)
}

// TestPagerDroppedManifestIsIncomplete ensures that a tag whose manifest could
// not be resolved does not silently vanish from what looks like a complete set.
func TestPagerDroppedManifestIsIncomplete(t *testing.T) {
	ctx := context.Background()

	now := time.Now().Format(time.RFC1123Z)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(responseTag{
			HasAdditional: false,
			Tags: []responseTagItem{
				{Name: "v1", ManifestDigest: "sha256:v1", LastModified: now},
				// Unparseable timestamp: this tag cannot be resolved.
				{Name: "v2", ManifestDigest: "sha256:v2", LastModified: "not a timestamp"},
			},
		})
	}))
	defer server.Close()

	client := newTestPagerClient(t, server)

	tags, err := client.Tags(ctx, "quay.io", "repo", "image")
	require.Error(t, err)
	assert.ErrorIs(t, err, api.ErrIncompleteTagList)

	incomplete, ok := api.IsIncompleteTagList(err)
	require.True(t, ok)
	require.Len(t, tags, 1)
	assert.Equal(t, "v1", tags[0].Tag)
	assert.Equal(t, tags, incomplete.Tags)
}
