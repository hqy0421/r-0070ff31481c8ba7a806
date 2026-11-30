package api

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestIncompleteTagListError(t *testing.T) {
	cause := errors.New("connection reset")
	e := NewIncompleteTagListError([]ImageTag{{Tag: "v1"}, {Tag: "v2"}}, cause)

	assert.ErrorIs(t, e, ErrIncompleteTagList)
	assert.ErrorIs(t, e, cause)

	got, ok := IsIncompleteTagList(e)
	require.True(t, ok)
	assert.Len(t, got.Tags, 2)

	wrapped := fmt.Errorf("fetching tags: %w", e)
	got, ok = IsIncompleteTagList(wrapped)
	require.True(t, ok)
	assert.Len(t, got.Tags, 2)

	_, ok = IsIncompleteTagList(errors.New("plain"))
	assert.False(t, ok)
	_, ok = IsIncompleteTagList(nil)
	assert.False(t, ok)

	assert.Contains(t, e.Error(), "incomplete tag list")
	assert.Contains(t, e.Error(), "connection reset")

	// No confirmed tags and no cause still produces a usable message.
	empty := NewIncompleteTagListError(nil, nil)
	assert.ErrorIs(t, empty, ErrIncompleteTagList)
	assert.Contains(t, empty.Error(), "0 tags confirmed")
}

func TestIsIncompleteTagList(t *testing.T) {
	cause := errors.New("boom")

	// A plain error wrapping the sentinel matches but carries no tags, so the
	// accessor reports false while errors.Is still succeeds.
	plain := fmt.Errorf("wrapped: %w", ErrIncompleteTagList)
	assert.True(t, errors.Is(plain, ErrIncompleteTagList))
	_, ok := IsIncompleteTagList(plain)
	assert.False(t, ok)

	// The concrete error is unwrapped through multiple layers.
	e := NewIncompleteTagListError([]ImageTag{{Tag: "v1"}}, cause)
	deep := fmt.Errorf("outer: %w", fmt.Errorf("inner: %w", e))
	got, ok := IsIncompleteTagList(deep)
	require.True(t, ok)
	assert.Equal(t, []ImageTag{{Tag: "v1"}}, got.Tags)
}

func TestDedupeTags(t *testing.T) {
	now := time.Now()

	tests := map[string]struct {
		in   []ImageTag
		want []ImageTag
	}{
		"nil stays nil": {
			in:   nil,
			want: nil,
		},
		"no duplicates passes through": {
			in:   []ImageTag{{Tag: "v1"}, {Tag: "v2"}},
			want: []ImageTag{{Tag: "v1"}, {Tag: "v2"}},
		},
		"duplicate tag keeps first occurrence": {
			in: []ImageTag{
				{Tag: "v1", SHA: "a"},
				{Tag: "v2", SHA: "b"},
				{Tag: "v1", SHA: "c"},
			},
			want: []ImageTag{
				{Tag: "v1", SHA: "a"},
				{Tag: "v2", SHA: "b"},
			},
		},
		"duplicate fills missing fields from later occurrence": {
			in: []ImageTag{
				{Tag: "v1"},
				{Tag: "v1", SHA: "a", Timestamp: now, OS: "linux", Architecture: "amd64"},
			},
			want: []ImageTag{
				{Tag: "v1", SHA: "a", Timestamp: now, OS: "linux", Architecture: "amd64"},
			},
		},
		"duplicate children are merged and deduplicated by SHA": {
			in: []ImageTag{
				{Tag: "v1", Children: []*ImageTag{{Tag: "v1", SHA: "a"}}},
				{Tag: "v1", Children: []*ImageTag{
					{Tag: "v1", SHA: "a"},
					{Tag: "v1", SHA: "b"},
				}},
			},
			want: []ImageTag{
				{Tag: "v1", Children: []*ImageTag{
					{Tag: "v1", SHA: "a"},
					{Tag: "v1", SHA: "b"},
				}},
			},
		},
		"untagged entries deduplicate by SHA": {
			in: []ImageTag{
				{SHA: "a", Timestamp: now},
				{SHA: "a", Timestamp: now},
				{SHA: "b", Timestamp: now},
			},
			want: []ImageTag{
				{SHA: "a", Timestamp: now},
				{SHA: "b", Timestamp: now},
			},
		},
		"fully empty entries are kept as-is": {
			in:   []ImageTag{{}, {}},
			want: []ImageTag{{}, {}},
		},
	}

	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, test.want, DedupeTags(test.in))
		})
	}
}
