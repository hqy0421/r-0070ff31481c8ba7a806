package docker

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/sirupsen/logrus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jetstack/version-checker/pkg/api"
)

// TestTagsPaginationCompleteness covers the scenario where the first page of
// tags is served but the connection drops while reading the second page.
func TestTagsPaginationCompleteness(t *testing.T) {
	log := logrus.NewEntry(logrus.New())
	ctx := context.Background()

	// newClient serves `pages` in order. When a request arrives for a page with
	// fail set, the handler hijacks the connection and closes it mid-response,
	// which surfaces to the client as a read error rather than a clean status.
	newClient := func(t *testing.T, failSecondPage bool) *Client {
		t.Helper()

		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Query().Get("page") {
			case "", "1":
				w.WriteHeader(http.StatusOK)
				_ = json.NewEncoder(w).Encode(TagResponse{
					Next: "https://registry.hub.docker.com/v2/repositories/testrepo/testimage/tags?page=2",
					Results: []Result{
						{Name: "v1.0.0", Timestamp: "2023-06-01T00:00:00Z", Digest: "sha256:v1",
							Images: []Image{{Digest: "sha256:v1", OS: "linux", Architecture: "amd64"}}},
					},
				})
			case "2":
				if failSecondPage {
					hj, ok := w.(http.Hijacker)
					if !ok {
						t.Fatal("response writer does not support hijacking")
					}
					conn, _, err := hj.Hijack()
					require.NoError(t, err)
					// Abruptly close the connection without a complete response.
					_ = conn.Close()
					return
				}
				w.WriteHeader(http.StatusOK)
				_ = json.NewEncoder(w).Encode(TagResponse{
					Results: []Result{
						{Name: "v2.0.0", Timestamp: "2023-06-02T00:00:00Z", Digest: "sha256:v2",
							Images: []Image{{Digest: "sha256:v2", OS: "linux", Architecture: "amd64"}}},
						// Repeat of the first page's tag, to exercise dedup.
						{Name: "v1.0.0", Timestamp: "2023-06-01T00:00:00Z", Digest: "sha256:v1",
							Images: []Image{{Digest: "sha256:v1", OS: "linux", Architecture: "amd64"}}},
					},
				})
			default:
				w.WriteHeader(http.StatusOK)
				_ = json.NewEncoder(w).Encode(TagResponse{})
			}
		}))
		t.Cleanup(server.Close)

		client := &Client{
			Client:  server.Client(),
			log:     log,
			Options: Options{Token: "testtoken"},
		}
		client.Transport = &hostnameOverride{RT: server.Client().Transport, Host: server.URL}
		return client
	}

	t.Run("dropped second page reports confirmed tags and incompleteness", func(t *testing.T) {
		client := newClient(t, true)

		tags, err := client.Tags(ctx, "NOT USED!", "testrepo", "testimage")
		require.Error(t, err)
		assert.ErrorIs(t, err, api.ErrIncompleteTagList)

		confirmed, ok := api.IsIncompleteTagList(err)
		require.True(t, ok)
		require.Len(t, tags, 1)
		assert.Equal(t, "v1.0.0", tags[0].Tag)
		assert.Equal(t, tags, confirmed.Tags)
	})

	t.Run("retry delivers the complete deduplicated set", func(t *testing.T) {
		client := newClient(t, false)

		tags, err := client.Tags(ctx, "NOT USED!", "testrepo", "testimage")
		require.NoError(t, err)

		// v1.0.0 appears on both pages but should be delivered once.
		require.Len(t, tags, 2)
		assert.ElementsMatch(t, []string{"v1.0.0", "v2.0.0"}, []string{tags[0].Tag, tags[1].Tag})
	})
}
