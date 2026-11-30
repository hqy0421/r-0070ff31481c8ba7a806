package metrics

import (
	"testing"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/sirupsen/logrus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func TestImageLookupIncomplete(t *testing.T) {
	reg := prometheus.NewRegistry()
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "pod", Namespace: "namespace"},
	}
	kubeClient := fake.NewClientBuilder().WithObjects(pod).Build()
	m := New(logrus.NewEntry(logrus.New()), reg, kubeClient)

	labels := buildLastUpdatedLabels("namespace", "pod", "container", "container", "url")

	m.ImageLookupIncomplete("namespace", "pod", "container", "container", "url", true)
	metric, err := m.containerImageIncomplete.GetMetricWith(labels)
	require.NoError(t, err)
	assert.Equal(t, float64(1), testutil.ToFloat64(metric))

	// A subsequent complete round must clear the flag rather than leave the
	// previous incomplete state behind.
	m.ImageLookupIncomplete("namespace", "pod", "container", "container", "url", false)
	metric, err = m.containerImageIncomplete.GetMetricWith(labels)
	require.NoError(t, err)
	assert.Equal(t, float64(0), testutil.ToFloat64(metric))

	m.RemoveImage("namespace", "pod", "container", "container")

	// The series is removed from the registry entirely.
	families, err := reg.Gather()
	require.NoError(t, err)
	for _, family := range families {
		if family.GetName() != "version_checker_tag_list_incomplete" {
			continue
		}
		assert.Empty(t, family.GetMetric(), "incomplete series should be removed")
	}
}
