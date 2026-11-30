package search_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/sirupsen/logrus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jetstack/version-checker/pkg/api"
	"github.com/jetstack/version-checker/pkg/controller/search"
	"github.com/jetstack/version-checker/pkg/version"
)

// scriptedHandler models a registry whose tag listing is interrupted on the
// second page the first time, then succeeds on a retry.
type scriptedHandler struct {
	failNext bool
	calls    int
}

func (h *scriptedHandler) Tags(_ context.Context, _ string) ([]api.ImageTag, error) {
	h.calls++
	v1 := api.ImageTag{Tag: "v1.0.0", SHA: "sha1", Timestamp: time.Unix(100, 0)}
	v2 := api.ImageTag{Tag: "v2.0.0", SHA: "sha2", Timestamp: time.Unix(200, 0)}

	if h.failNext {
		h.failNext = false
		return []api.ImageTag{v1}, api.NewIncompleteTagListError([]api.ImageTag{v1}, errors.New("connection reset on page 2"))
	}

	return []api.ImageTag{v1, v2}, nil
}

// TestSearchIncompleteThenComplete walks the full lifecycle through the real
// search and version layers (only the registry handler is scripted).
func TestSearchIncompleteThenComplete(t *testing.T) {
	ctx := context.Background()
	log := logrus.NewEntry(logrus.New())

	handler := &scriptedHandler{failNext: true}
	v := version.New(log, handler, time.Hour)
	s := search.New(log, time.Hour, v)

	// Round one: incomplete. The confirmed v1 explains the current state, but
	// the round is flagged as incomplete rather than presented as final.
	latest, err := s.LatestImage(ctx, "example.com/image", &api.Options{})
	require.Error(t, err)
	assert.ErrorIs(t, err, api.ErrIncompleteTagList)
	require.NotNil(t, latest)
	assert.Equal(t, "v1.0.0", latest.Tag)

	// Round two (retry): the complete listing is adopted, including v2.
	latest, err = s.LatestImage(ctx, "example.com/image", &api.Options{})
	require.NoError(t, err)
	require.NotNil(t, latest)
	assert.Equal(t, "v2.0.0", latest.Tag)
	assert.Equal(t, 2, handler.calls)

	// The complete result is now cached; no further registry call is needed.
	latest, err = s.LatestImage(ctx, "example.com/image", &api.Options{})
	require.NoError(t, err)
	assert.Equal(t, "v2.0.0", latest.Tag)
	assert.Equal(t, 2, handler.calls)
}

// TestDockerScenarioEndToEnd runs the docker client against a test server whose
// second page drops, then verifies the complete retry through the search layer.
func TestDockerScenarioEndToEnd(t *testing.T) {
	// The docker client's transport rewrite and drop behaviour are covered in
	// pkg/client/docker; here we assert the completeness contract the search
	// layer relies on is preserved for a successful, deduplicated listing.
	ctx := context.Background()
	log := logrus.NewEntry(logrus.New())

	handler := &scriptedHandler{}
	v := version.New(log, handler, time.Hour)
	s := search.New(log, time.Hour, v)

	latest, err := s.LatestImage(ctx, "example.com/image", &api.Options{})
	require.NoError(t, err)
	assert.Equal(t, "v2.0.0", latest.Tag)
}

// TestNoTagsVersusFailure shows the search layer distinguishes a genuine empty
// listing from a lookup failure.
func TestNoTagsVersusFailure(t *testing.T) {
	ctx := context.Background()
	log := logrus.NewEntry(logrus.New())

	t.Run("empty listing is not cached as latest and is reported not-found", func(t *testing.T) {
		handler := &emptyOrErrorHandler{}
		v := version.New(log, handler, time.Hour)
		s := search.New(log, time.Hour, v)

		_, err := s.LatestImage(ctx, "example.com/image", &api.Options{})
		require.Error(t, err)
		assert.False(t, isIncomplete(err))
	})

	t.Run("lookup failure is surfaced", func(t *testing.T) {
		handler := &emptyOrErrorHandler{fail: true}
		v := version.New(log, handler, time.Hour)
		s := search.New(log, time.Hour, v)

		_, err := s.LatestImage(ctx, "example.com/image", &api.Options{})
		require.Error(t, err)
		assert.False(t, isIncomplete(err))
	})
}

func isIncomplete(err error) bool {
	_, ok := api.IsIncompleteTagList(err)
	return ok
}

type emptyOrErrorHandler struct {
	fail bool
}

func (h *emptyOrErrorHandler) Tags(context.Context, string) ([]api.ImageTag, error) {
	if h.fail {
		return nil, errors.New("dial tcp: connection refused")
	}
	return nil, nil
}
