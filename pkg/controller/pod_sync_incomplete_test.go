package controller

import (
	"context"
	"errors"
	"testing"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/sirupsen/logrus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/jetstack/version-checker/pkg/api"
	"github.com/jetstack/version-checker/pkg/controller/checker"
	fakesearch "github.com/jetstack/version-checker/pkg/controller/internal/fake/search"
	"github.com/jetstack/version-checker/pkg/metrics"
)

// TestController_CheckContainer_IncompleteListing verifies that an interrupted
// tag listing is reflected in monitoring: the retained latest version is
// published, and the incomplete flag is exposed.
func TestController_CheckContainer_IncompleteListing(t *testing.T) {
	t.Parallel()

	log := logrus.NewEntry(logrus.New())
	reg := prometheus.NewRegistry()

	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "test-pod", Namespace: "default"},
		Spec: corev1.PodSpec{
			Containers: []corev1.Container{
				{Name: "main-container", Image: "docker.io/example/image:v1.0.0"},
			},
		},
		Status: corev1.PodStatus{
			ContainerStatuses: []corev1.ContainerStatus{
				{Name: "main-container", ImageID: "docker.io/example/image@sha1"},
			},
		},
	}

	kubeClient := fake.NewClientBuilder().WithObjects(pod).Build()
	metrics := metrics.New(log, reg, kubeClient)

	// The retained (last confirmed) latest version is v2; the current image is
	// still resolvable from the confirmed tags.
	incompleteErr := func() error {
		return api.NewIncompleteTagListError(
			[]api.ImageTag{{Tag: "v1.0.0", SHA: "sha1"}},
			errors.New("connection reset while reading page 2"),
		)
	}
	searcher := fakesearch.New().
		WithLatest(&api.ImageTag{Tag: "v2.0.0", SHA: "sha2"}, incompleteErr()).
		WithCurrent(&api.ImageTag{Tag: "v1.0.0", SHA: "sha1"}, incompleteErr())

	controller := &PodReconciler{
		Log:            log,
		VersionChecker: checker.New(searcher),
		Metrics:        metrics,
		defaultTestAll: true,
	}

	require.NoError(t, controller.checkContainer(
		context.Background(), log, pod, &pod.Spec.Containers[0], "container", &api.Options{},
	))

	families, err := reg.Gather()
	require.NoError(t, err)

	incomplete := findMetricWithLabels(t, families, "version_checker_tag_list_incomplete", map[string]string{
		"namespace": "default",
		"pod":       "test-pod",
		"container": "main-container",
		"image":     "docker.io/example/image",
	})
	assert.Equal(t, float64(1), incomplete.GetGauge().GetValue())

	// The last confirmed latest version is still published.
	version := findMetricWithLabels(t, families, "version_checker_is_latest_version", map[string]string{
		"namespace":      "default",
		"pod":            "test-pod",
		"container":      "main-container",
		"latest_version": "v2.0.0",
	})
	assert.Equal(t, float64(0), version.GetGauge().GetValue())
}
