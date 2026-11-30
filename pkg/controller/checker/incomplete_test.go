package checker

import (
	"context"
	"errors"
	"testing"

	"github.com/sirupsen/logrus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"

	"github.com/jetstack/version-checker/pkg/api"
	fakesearch "github.com/jetstack/version-checker/pkg/controller/internal/fake/search"
)

// TestContainerIncompleteListing covers how a failed (second-page) tag listing
// is reflected in the checker result: the last confirmed version explains the
// current state, while the result is marked incomplete.
func TestContainerIncompleteListing(t *testing.T) {
	log := logrus.NewEntry(logrus.New())

	newPod := func(imageID string) (*corev1.Pod, *corev1.Container) {
		return &corev1.Pod{
				Status: corev1.PodStatus{
					ContainerStatuses: []corev1.ContainerStatus{
						{Name: "test-name", ImageID: imageID},
					},
				},
			}, &corev1.Container{
				Name:  "test-name",
				Image: "docker.io/example/image:v1.0.0",
			}
	}

	incompleteErr := func() error {
		return api.NewIncompleteTagListError(
			[]api.ImageTag{{Tag: "v1.0.0", SHA: "sha1"}},
			errors.New("connection reset while reading page 2"),
		)
	}

	t.Run("retains last confirmed latest version and marks incomplete", func(t *testing.T) {
		fake := fakesearch.New().
			WithLatest(&api.ImageTag{Tag: "v2.0.0", SHA: "sha2"}, incompleteErr()).
			WithCurrent(&api.ImageTag{Tag: "v1.0.0", SHA: "sha1"}, incompleteErr())
		checker := New(fake)

		pod, container := newPod("docker.io/example/image@sha1")

		result, err := checker.Container(context.Background(), log, pod, container, &api.Options{})
		require.NoError(t, err)
		require.NotNil(t, result)

		assert.True(t, result.Incomplete)
		assert.Equal(t, "v2.0.0", result.LatestVersion)

		// The running image is still found in the confirmed tags, so availability
		// is known to be true even though the listing is incomplete.
		require.NotNil(t, result.Available)
		assert.True(t, *result.Available)
	})

	t.Run("incomplete listing cannot claim the image is unavailable", func(t *testing.T) {
		// The running image is not among the confirmed tags; because the listing
		// is incomplete, absence must not be reported as unavailable.
		fake := fakesearch.New().
			WithLatest(&api.ImageTag{Tag: "v1.0.0", SHA: "sha1"}, incompleteErr()).
			WithCurrent(nil, incompleteErr())
		checker := New(fake)

		pod, container := newPod("docker.io/example/image@sha_missing")

		result, err := checker.Container(context.Background(), log, pod, container, &api.Options{})
		require.NoError(t, err)
		require.NotNil(t, result)
		assert.True(t, result.Incomplete)
		assert.Nil(t, result.Available)
	})

	t.Run("no previous version and incomplete listing yields no result", func(t *testing.T) {
		// Nothing confirmed this round or previously: selection cannot produce a
		// result, which is distinct from "no tags exist".
		werr := api.NewIncompleteTagListError(nil, errors.New("dial tcp: connection reset"))
		fake := fakesearch.New().WithLatest(nil, werr).WithCurrent(nil, werr)
		checker := New(fake)

		pod, container := newPod("docker.io/example/image@sha1")

		_, err := checker.Container(context.Background(), log, pod, container, &api.Options{})
		require.Error(t, err)
		assert.ErrorIs(t, err, api.ErrIncompleteTagList)
	})

	t.Run("sha comparison still reports retained version and incompleteness", func(t *testing.T) {
		// UseSHA selects the newest tag by timestamp; an incomplete listing
		// resolves against the retained set and is still flagged.
		fake := fakesearch.New().
			WithLatest(&api.ImageTag{Tag: "v2.0.0", SHA: "sha2"}, incompleteErr()).
			WithCurrent(&api.ImageTag{Tag: "v1.0.0", SHA: "sha1"}, incompleteErr())
		checker := New(fake)

		pod, container := newPod("docker.io/example/image@sha1")

		result, err := checker.Container(context.Background(), log, pod, container, &api.Options{UseSHA: true})
		require.NoError(t, err)
		require.NotNil(t, result)
		assert.True(t, result.Incomplete)
		assert.Equal(t, "v2.0.0@sha2", result.LatestVersion)
	})
}
