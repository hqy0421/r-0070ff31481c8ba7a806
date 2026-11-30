package version

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/sirupsen/logrus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jetstack/version-checker/pkg/api"
	"github.com/jetstack/version-checker/pkg/cache"
	versionerrors "github.com/jetstack/version-checker/pkg/version/errors"
)

// scriptedClient returns a scripted sequence of tag listings, one per call, so
// tests can model an incomplete listing followed by a complete retry.
type scriptedClient struct {
	responses []scriptedResponse
	calls     int
}

type scriptedResponse struct {
	tags []api.ImageTag
	err  error
}

func (s *scriptedClient) Tags(_ context.Context, _ string) ([]api.ImageTag, error) {
	// Count every invocation so tests can assert the query cadence, but repeat
	// the final response once the script is exhausted instead of panicking.
	idx := s.calls
	if idx >= len(s.responses) {
		idx = len(s.responses) - 1
	}
	s.calls++

	return s.responses[idx].tags, s.responses[idx].err
}

func newScriptedVersion(t *testing.T, cacheTimeout time.Duration, responses ...scriptedResponse) (*Version, *scriptedClient) {
	t.Helper()
	client := &scriptedClient{responses: responses}
	log := logrus.NewEntry(logrus.New())
	v := &Version{log: log, client: client}
	v.imageCache = cache.New(log, cacheTimeout, v)
	return v, client
}

var (
	v1Only = []api.ImageTag{{Tag: "v1.0.0", SHA: "sha1", Timestamp: parseTime("2023-06-01T00:00:00Z")}}
	v1v2   = []api.ImageTag{
		{Tag: "v1.0.0", SHA: "sha1", Timestamp: parseTime("2023-06-01T00:00:00Z")},
		{Tag: "v2.0.0", SHA: "sha2", Timestamp: parseTime("2023-06-02T00:00:00Z")},
	}
)

// TestLatestTagFromImageIncomplete walks the pagination-failure lifecycle:
// the first query only confirms v1 because the second page connection drops;
// a retry then returns the complete set including v2.
func TestLatestTagFromImageIncomplete(t *testing.T) {
	ctx := context.Background()
	dropErr := api.NewIncompleteTagListError(v1Only, errors.New("connection reset while reading page 2"))

	v, client := newScriptedVersion(t, time.Hour,
		scriptedResponse{tags: v1Only, err: dropErr}, // first page only
		scriptedResponse{tags: v1v2},                 // retry completes
	)

	// First round: incomplete, but the confirmed v1 can still explain state.
	tag, err := v.LatestTagFromImage(ctx, "example.com/image", &api.Options{})
	require.Error(t, err)
	assert.ErrorIs(t, err, api.ErrIncompleteTagList)
	require.NotNil(t, tag)
	assert.Equal(t, "v1.0.0", tag.Tag)
	incomplete, ok := api.IsIncompleteTagList(err)
	require.True(t, ok)
	assert.Same(t, tag, incomplete.LatestImage)

	// A retry within the same period must re-query rather than serve the
	// partial result from cache, and only then adopt the complete conclusion.
	tag, err = v.LatestTagFromImage(ctx, "example.com/image", &api.Options{})
	require.NoError(t, err)
	require.NotNil(t, tag)
	assert.Equal(t, "v2.0.0", tag.Tag)
	assert.Equal(t, 2, client.calls)

	// Now the complete set is cached and served without another query.
	tag, err = v.LatestTagFromImage(ctx, "example.com/image", &api.Options{})
	require.NoError(t, err)
	assert.Equal(t, "v2.0.0", tag.Tag)
	assert.Equal(t, 2, client.calls)
}

// TestLatestTagFromImageRetainsLastConfirmed ensures that once a complete
// listing has been seen, a later incomplete round keeps the last confirmed
// latest version while still reporting the round as incomplete.
func TestLatestTagFromImageRetainsLastConfirmed(t *testing.T) {
	ctx := context.Background()

	v, client := newScriptedVersion(t, time.Hour,
		scriptedResponse{tags: v1v2}, // complete: v2 is latest
		scriptedResponse{tags: v1Only, err: api.NewIncompleteTagListError(v1Only, errors.New("page 2 failed"))},
	)

	tag, err := v.LatestTagFromImage(ctx, "example.com/image", &api.Options{})
	require.NoError(t, err)
	assert.Equal(t, "v2.0.0", tag.Tag)

	// Simulate the cached complete listing expiring so the next check re-queries.
	v.imageCache.Delete("example.com/image")

	// The next query only confirms v1, but the last confirmed latest (v2) is
	// retained and the incompleteness is surfaced.
	tag, err = v.LatestTagFromImage(ctx, "example.com/image", &api.Options{})
	require.Error(t, err)
	assert.ErrorIs(t, err, api.ErrIncompleteTagList)
	require.NotNil(t, tag)
	assert.Equal(t, "v2.0.0", tag.Tag)
	assert.Equal(t, 2, client.calls)
}

// TestLatestTagFromImageNoTagsVsFailure ensures an empty complete listing is
// reported distinctly from a lookup failure.
func TestLatestTagFromImageNoTagsVsFailure(t *testing.T) {
	ctx := context.Background()

	t.Run("empty complete listing is not a failure", func(t *testing.T) {
		v, _ := newScriptedVersion(t, time.Hour, scriptedResponse{tags: nil})
		tag, err := v.LatestTagFromImage(ctx, "example.com/image", &api.Options{})
		assert.Nil(t, tag)
		require.Error(t, err)
		assert.True(t, versionerrors.IsNoVersionFound(err))
		assert.NotErrorIs(t, err, api.ErrIncompleteTagList)
	})

	t.Run("lookup failure is distinguishable from no tags", func(t *testing.T) {
		v, _ := newScriptedVersion(t, time.Hour, scriptedResponse{err: fmt.Errorf("dial tcp: connection refused")})
		tag, err := v.LatestTagFromImage(ctx, "example.com/image", &api.Options{})
		assert.Nil(t, tag)
		require.Error(t, err)
		assert.False(t, versionerrors.IsNoVersionFound(err))
		assert.NotErrorIs(t, err, api.ErrIncompleteTagList)
	})
}

func TestCurrentImageIncomplete(t *testing.T) {
	ctx := context.Background()
	dropErr := api.NewIncompleteTagListError(v1Only, errors.New("connection reset"))

	v, _ := newScriptedVersion(t, time.Hour, scriptedResponse{tags: v1Only, err: dropErr})

	// The running image is still resolvable from the confirmed tags.
	img, err := v.CurrentImage(ctx, "example.com/image", "sha1", "v1.0.0")
	require.Error(t, err)
	assert.ErrorIs(t, err, api.ErrIncompleteTagList)
	require.NotNil(t, img)
	assert.Equal(t, "v1.0.0", img.Tag)
}

func TestResolveSHAToTagIncomplete(t *testing.T) {
	ctx := context.Background()
	dropErr := api.NewIncompleteTagListError(v1Only, errors.New("connection reset"))

	v, _ := newScriptedVersion(t, time.Hour, scriptedResponse{tags: v1Only, err: dropErr})

	tag, err := v.ResolveSHAToTag(ctx, "example.com/image", "sha1")
	require.Error(t, err)
	assert.ErrorIs(t, err, api.ErrIncompleteTagList)
	assert.Equal(t, "v1.0.0", tag)
}

func TestFetchIncomplete(t *testing.T) {
	ctx := context.Background()
	dropErr := api.NewIncompleteTagListError(v1Only, errors.New("connection reset"))

	v, _ := newScriptedVersion(t, time.Hour, scriptedResponse{tags: v1Only, err: dropErr})

	got, err := v.Fetch(ctx, "example.com/image", nil)
	require.Error(t, err)
	assert.ErrorIs(t, err, api.ErrIncompleteTagList)
	assert.Equal(t, []api.ImageTag(v1Only), got)
}
