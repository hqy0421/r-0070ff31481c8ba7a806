package fallback

import (
	"context"
	"errors"
	"testing"

	"github.com/sirupsen/logrus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jetstack/version-checker/pkg/api"
)

type fakeClient struct {
	name  string
	tags  []api.ImageTag
	err   error
	calls int
}

func (f *fakeClient) Name() string                              { return f.name }
func (f *fakeClient) IsHost(string) bool                        { return true }
func (f *fakeClient) RepoImageFromPath(string) (string, string) { return "", "" }
func (f *fakeClient) Tags(context.Context, string, string, string) ([]api.ImageTag, error) {
	f.calls++
	return f.tags, f.err
}

func newFallback(t *testing.T, clients ...api.ImageClient) *Client {
	t.Helper()
	c, err := New(context.Background(), logrus.NewEntry(logrus.New()), clients)
	require.NoError(t, err)
	return c
}

func TestTagsComplete(t *testing.T) {
	first := &fakeClient{name: "first", err: errors.New("nope")}
	second := &fakeClient{name: "second", tags: []api.ImageTag{{Tag: "v1"}}}
	c := newFallback(t, first, second)

	tags, err := c.Tags(context.Background(), "host", "repo", "image")
	require.NoError(t, err)
	require.Len(t, tags, 1)

	// The successful client is cached for the host.
	cached, ok := c.hostCache.Get("host")
	require.True(t, ok)
	assert.Same(t, second, cached)
}

func TestTagsIncompleteNotCached(t *testing.T) {
	partial := api.NewIncompleteTagListError(
		[]api.ImageTag{{Tag: "v1"}},
		errors.New("connection reset"),
	)
	first := &fakeClient{name: "first", tags: []api.ImageTag{{Tag: "v1"}}, err: partial}
	second := &fakeClient{name: "second", err: errors.New("nope")}
	c := newFallback(t, first, second)

	tags, err := c.Tags(context.Background(), "host", "repo", "image")
	require.Error(t, err)
	assert.ErrorIs(t, err, api.ErrIncompleteTagList)
	// The confirmed tags are passed through rather than discarded.
	require.Len(t, tags, 1)
	assert.Equal(t, "v1", tags[0].Tag)

	// An incomplete client must not be cached: the next attempt has to retry.
	_, ok := c.hostCache.Get("host")
	assert.False(t, ok)
}

func TestTagsIncompleteNotPreferredOverComplete(t *testing.T) {
	partial := api.NewIncompleteTagListError(
		[]api.ImageTag{{Tag: "v1"}},
		errors.New("page 2 failed"),
	)
	first := &fakeClient{name: "first", tags: []api.ImageTag{{Tag: "v1"}}, err: partial}
	second := &fakeClient{name: "second", tags: []api.ImageTag{{Tag: "v1"}, {Tag: "v2"}}}
	c := newFallback(t, first, second)

	tags, err := c.Tags(context.Background(), "host", "repo", "image")
	require.NoError(t, err)
	// The complete client wins and only its complete set is delivered.
	require.Len(t, tags, 2)

	cached, ok := c.hostCache.Get("host")
	require.True(t, ok)
	assert.Same(t, second, cached)
}

func TestTagsAllFail(t *testing.T) {
	first := &fakeClient{name: "first", err: errors.New("nope")}
	second := &fakeClient{name: "second", err: errors.New("nope")}
	c := newFallback(t, first, second)

	tags, err := c.Tags(context.Background(), "host", "repo", "image")
	require.Error(t, err)
	assert.NotErrorIs(t, err, api.ErrIncompleteTagList)
	assert.Nil(t, tags)
}

// TestTagsCachedClientIncompleteFallsBack covers a host whose cached client can
// only return a partial listing: the other clients must still be tried, and
// the partial listing is only used if none of them completes.
func TestTagsCachedClientIncompleteFallsBack(t *testing.T) {
	partial := api.NewIncompleteTagListError(
		[]api.ImageTag{{Tag: "v1"}},
		errors.New("connection reset"),
	)
	cached := &fakeClient{name: "cached", tags: []api.ImageTag{{Tag: "v1"}}, err: partial}
	complete := &fakeClient{name: "complete", tags: []api.ImageTag{{Tag: "v1"}, {Tag: "v2"}}}
	c := newFallback(t, cached, complete)

	// Seed the host cache with the client that will only return a partial
	// listing.
	c.hostCache.SetDefault("host", cached)

	tags, err := c.Tags(context.Background(), "host", "repo", "image")
	require.NoError(t, err)
	require.Len(t, tags, 2)
	assert.Equal(t, 1, cached.calls)
	assert.Equal(t, 1, complete.calls)

	// The complete client replaces the partial one in the cache.
	cachedClient, ok := c.hostCache.Get("host")
	require.True(t, ok)
	assert.Same(t, complete, cachedClient)
}

// TestTagsCachedClientIncompleteOnly covers a host where the cached client
// returns a partial listing and no other client completes: the confirmed tags
// are returned alongside the incompleteness marker.
func TestTagsCachedClientIncompleteOnly(t *testing.T) {
	partial := api.NewIncompleteTagListError(
		[]api.ImageTag{{Tag: "v1"}},
		errors.New("connection reset"),
	)
	cached := &fakeClient{name: "cached", tags: []api.ImageTag{{Tag: "v1"}}, err: partial}
	failing := &fakeClient{name: "failing", err: errors.New("nope")}
	c := newFallback(t, cached, failing)
	c.hostCache.SetDefault("host", cached)

	tags, err := c.Tags(context.Background(), "host", "repo", "image")
	require.Error(t, err)
	assert.ErrorIs(t, err, api.ErrIncompleteTagList)
	require.Len(t, tags, 1)
	assert.Equal(t, "v1", tags[0].Tag)

	// The cached client is queried once, not twice within the same round.
	assert.Equal(t, 1, cached.calls)
	assert.Equal(t, 1, failing.calls)
}
