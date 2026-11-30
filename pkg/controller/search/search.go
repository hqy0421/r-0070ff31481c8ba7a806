package search

import (
	"context"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"time"

	"github.com/sirupsen/logrus"

	"github.com/jetstack/version-checker/pkg/api"
	"github.com/jetstack/version-checker/pkg/cache"
	"github.com/jetstack/version-checker/pkg/version"
)

// Searcher is the interface for Search to facilitate testing.
type Searcher interface {
	LatestImage(context.Context, string, *api.Options) (*api.ImageTag, error)
	ResolveSHAToTag(ctx context.Context, imageURL string, imageSHA string) (string, error)
	CurrentImage(ctx context.Context, imageURL, imageSHA, imageTag string) (*api.ImageTag, error)
}

// Ensure The search Struct implements a cacheHandler
var _ cache.Handler = (*Search)(nil)

// Search is the implementation for the searching and caching of image URLs.
type Search struct {
	log *logrus.Entry

	versionGetter *version.Version
	searchCache   *cache.Cache
}

// New creates a new Search for querying searches over image tags.
func New(log *logrus.Entry, cacheTimeout time.Duration, versionGetter *version.Version) *Search {
	s := &Search{
		log:           log.WithField("module", "search"),
		versionGetter: versionGetter,
	}

	s.searchCache = cache.New(s.log, cacheTimeout, s)

	return s
}

func (s *Search) Fetch(ctx context.Context, imageURL string, opts *api.Options) (any, error) {
	latestImage, err := s.versionGetter.LatestTagFromImage(ctx, imageURL, opts)

	// An incomplete listing still yields the last confirmed version, which is
	// worth using to explain the current state, but it must not be cached as the
	// latest: the next check must retry until a complete listing is obtained.
	if _, incomplete := api.IsIncompleteTagList(err); incomplete {
		return nil, err
	}
	if err != nil {
		return nil, err
	}

	return latestImage, nil
}

// LatestImage will get the latest image given an image URL and options. If not
// found in the cache, or is too old, then will do a fresh lookup and commit to
// the cache.
//
// If the fresh lookup cannot be completed, the last confirmed latest image is
// returned together with an error wrapping api.ErrIncompleteTagList. If there
// is no previously confirmed image, the error is returned alone.
func (s *Search) LatestImage(ctx context.Context, imageURL string, opts *api.Options) (*api.ImageTag, error) {
	hashIndex, err := calculateHashIndex(imageURL, opts)
	if err != nil {
		return nil, err
	}

	latestImage, err := s.searchCache.Get(ctx, hashIndex, imageURL, opts)
	if err == nil {
		return latestImage.(*api.ImageTag), nil
	}

	incomplete, ok := api.IsIncompleteTagList(err)
	if !ok {
		return nil, err
	}

	// The version layer selects from the retained/confirmed candidates when the
	// listing is incomplete, so its latest image (if any) is the last confirmed
	// one. It is returned alongside the incompleteness marker but not cached.
	return incomplete.LatestImage, err
}

func (s *Search) ResolveSHAToTag(ctx context.Context, imageURL string, imageSHA string) (string, error) {
	tag, err := s.versionGetter.ResolveSHAToTag(ctx, imageURL, imageSHA)
	if err != nil {
		return "", fmt.Errorf("failed to resolve sha to tag: %w", err)
	}

	return tag, err
}

func (s *Search) CurrentImage(ctx context.Context, imageURL, imageSHA, imageTag string) (*api.ImageTag, error) {
	return s.versionGetter.CurrentImage(ctx, imageURL, imageSHA, imageTag)
}

// calculateHashIndex returns a hash index given an imageURL and options.
func calculateHashIndex(imageURL string, opts *api.Options) (string, error) {
	optsJSON, err := json.Marshal(opts)
	if err != nil {
		return "", fmt.Errorf("failed to marshal options: %s", err)
	}

	hash := fnv.New32()
	if _, err := hash.Write(append(optsJSON, []byte(imageURL)...)); err != nil {
		return "", fmt.Errorf("failed to calculate search hash: %s", err)
	}

	return fmt.Sprintf("%d", hash.Sum32()), nil
}
