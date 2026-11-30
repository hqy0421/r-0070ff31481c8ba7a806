package api

import (
	"context"
	"time"
)

// ImageTag describes a container image tag.
type ImageTag struct {
	Tag          string       `json:"tag"`
	SHA          string       `json:"sha"`
	Timestamp    time.Time    `json:"timestamp"`
	OS           OS           `json:"os,omitempty"`
	Architecture Architecture `json:"architecture,omitempty"`

	// If this is a Manifest list we need to keep them together
	Children []*ImageTag `json:"children,omitempty"`
}

func (i *ImageTag) MatchesSHA(sha string) bool {
	if sha == i.SHA {
		return true
	}
	for _, known := range i.Children {
		if known.SHA == sha {
			return true
		}
	}
	return false
}

// DedupeTags returns tags with duplicate entries removed, preserving the order
// of first appearance. Tags are identified by their tag name, falling back to
// their SHA for untagged manifests. Duplicate entries have their children
// merged (deduplicated by SHA) and any missing identifying fields filled in
// from later occurrences.
//
// Deduplication is scoped to the given slice: it exists so that paging, retries
// or overlapping pages within a single listing query do not produce duplicate
// candidates. It carries no state between queries.
func DedupeTags(tags []ImageTag) []ImageTag {
	if len(tags) == 0 {
		return tags
	}

	indexes := make(map[string]int, len(tags))
	out := make([]ImageTag, 0, len(tags))

	for i := range tags {
		tag := tags[i]
		key := tag.Tag
		if key == "" {
			key = tag.SHA
		}

		// Nothing identifies this entry, so it cannot be deduplicated. Keep it
		// as-is rather than silently dropping data.
		if key == "" {
			out = append(out, tag)
			continue
		}

		if idx, ok := indexes[key]; ok {
			mergeImageTag(&out[idx], &tag)
			continue
		}

		indexes[key] = len(out)
		out = append(out, tag)
	}

	return out
}

// mergeImageTag folds src into dst, keeping dst's identifying fields and
// appending any children that are not already present.
func mergeImageTag(dst, src *ImageTag) {
	if dst.SHA == "" {
		dst.SHA = src.SHA
	}
	if dst.Timestamp.IsZero() {
		dst.Timestamp = src.Timestamp
	}
	if dst.OS == "" {
		dst.OS = src.OS
	}
	if dst.Architecture == "" {
		dst.Architecture = src.Architecture
	}

	if len(src.Children) == 0 {
		return
	}

	known := make(map[string]struct{}, len(dst.Children))
	for _, child := range dst.Children {
		if child != nil {
			known[child.SHA] = struct{}{}
		}
	}

	children := make([]*ImageTag, len(dst.Children), len(dst.Children)+len(src.Children))
	copy(children, dst.Children)
	for _, child := range src.Children {
		if child == nil {
			continue
		}
		if _, ok := known[child.SHA]; ok {
			continue
		}
		known[child.SHA] = struct{}{}
		children = append(children, child)
	}
	dst.Children = children
}

type Platform struct {
	OS           OS
	Architecture Architecture
}

type OS string
type Architecture string

// ImageClient represents a image registry client that can list available tags
// for image URLs.
type ImageClient interface {
	// Returns the name of the client
	Name() string

	// IsHost will return true if this client is appropriate for the given
	// host.
	IsHost(host string) bool

	// RepoImage will return the registries repository and image, from a given
	// URL path.
	RepoImageFromPath(path string) (string, string)

	// Tags will return the available tags for the given host, repo, and image
	// using that client.
	//
	// If the registry listing could not be completed (for example a later page
	// failed), implementations return the tags confirmed so far together with
	// an *IncompleteTagListError. An empty, nil-error result means the listing
	// completed and the repository genuinely has no tags.
	Tags(ctx context.Context, host, repo, image string) ([]ImageTag, error)
}
