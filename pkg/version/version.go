package version

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"time"

	"github.com/sirupsen/logrus"

	"github.com/jetstack/version-checker/pkg/api"
	"github.com/jetstack/version-checker/pkg/client"

	"github.com/jetstack/version-checker/pkg/cache"
	versionerrors "github.com/jetstack/version-checker/pkg/version/errors"
)

var _ cache.Handler = (*Version)(nil)

type Version struct {
	log *logrus.Entry

	client     client.ClientHandler
	imageCache *cache.Cache

	// retained holds the last confirmed candidate set per image URL. It is
	// updated from every completed listing (and seeded from the tags confirmed
	// during a first incomplete listing) so an interrupted round can still
	// explain the current state without replacing a fuller, previously
	// confirmed set with a smaller partial one.
	retainedMu sync.Mutex
	retained   map[string][]api.ImageTag
}

func New(log *logrus.Entry, client client.ClientHandler, cacheTimeout time.Duration) *Version {
	log = log.WithField("module", "version_getter")

	v := &Version{
		log:      log,
		client:   client,
		retained: make(map[string][]api.ImageTag),
	}

	v.imageCache = cache.New(log, cacheTimeout, v)

	return v
}

// LatestTagFromImage will return the latest tag given an imageURL, according
// to the given options.
//
// When the tag listing cannot be completed, the last confirmed candidate set is
// used for selection and the returned error wraps api.ErrIncompleteTagList, so
// callers can use the result to explain the current state while knowing this
// round of querying did not finish. A successful return always reflects a
// complete listing.
func (v *Version) LatestTagFromImage(ctx context.Context, imageURL string, opts *api.Options) (*api.ImageTag, error) {
	tags, err := v.candidateTags(ctx, imageURL)
	if len(tags) == 0 {
		return nil, err
	}

	tag, selectErr := latestTag(imageURL, opts, tags)
	if selectErr != nil {
		// No candidate matched the options. The listing error (if any) explains
		// why the candidate set may be incomplete, so prefer it.
		if err != nil {
			return nil, err
		}
		return nil, selectErr
	}

	if incomplete, ok := api.IsIncompleteTagList(err); ok {
		incomplete.LatestImage = tag
	}

	return tag, err
}

// candidateTags returns the tags to select from for imageURL.
//
// A cached listing is always a complete listing from a recent round, so it is
// served without error. Otherwise a fresh listing is fetched; if that cannot be
// completed, the last confirmed set is returned alongside an error wrapping
// api.ErrIncompleteTagList.
func (v *Version) candidateTags(ctx context.Context, imageURL string) ([]api.ImageTag, error) {
	if item, ok := v.imageCache.Peek(imageURL); ok {
		if cached, ok := item.([]api.ImageTag); ok && len(cached) > 0 {
			return cached, nil
		}
	}

	return v.fetchCandidates(ctx, imageURL)
}

// fetchCandidates performs a fresh listing for imageURL and reconciles the
// result with what was previously confirmed.
func (v *Version) fetchCandidates(ctx context.Context, imageURL string) ([]api.ImageTag, error) {
	tags, err := v.fetchTagsBestEffort(ctx, imageURL)
	if err == nil {
		v.log.WithField("image", imageURL).Debugf("fetched %v tags", len(tags))
		// Only complete listings are cached, so a later aspiration for a new
		// conclusion never reads a partial result as if it were complete.
		v.imageCache.Update(imageURL, tags)
		v.setRetained(imageURL, tags)
		return tags, nil
	}

	if _, incomplete := api.IsIncompleteTagList(err); !incomplete {
		return nil, err
	}

	// Incomplete listing: keep the last confirmed candidate set rather than
	// replacing it with the (possibly smaller) set confirmed this round.
	if retained, found := v.getRetained(imageURL); found {
		v.log.WithField("image", imageURL).
			Warnf("tag listing incomplete, retaining %v previously confirmed tags: %s", len(retained), err)
		return retained, err
	}

	if len(tags) > 0 {
		v.log.WithField("image", imageURL).
			Warnf("tag listing incomplete, using %v tags confirmed this round: %s", len(tags), err)
		v.setRetained(imageURL, tags)
		return tags, err
	}

	v.log.WithField("image", imageURL).
		Warnf("tag listing incomplete, no tags confirmed: %s", err)
	return nil, err
}

// fetchTagsBestEffort performs a single listing attempt. On success it returns
// the complete set. If the listing is incomplete it returns the tags confirmed
// so far (which may be empty) together with an error wrapping
// api.ErrIncompleteTagList. An empty, error-free listing is reported as
// "no tags found", which is distinct from a failed lookup.
func (v *Version) fetchTagsBestEffort(ctx context.Context, imageURL string) ([]api.ImageTag, error) {
	tags, err := v.client.Tags(ctx, imageURL)
	if err == nil {
		// An empty, error-free listing means the repository genuinely has no
		// tags, which is distinct from a failed lookup.
		if len(tags) == 0 {
			return nil, versionerrors.NewVersionErrorNotFound("no tags found for given image URL: %q", imageURL)
		}
		return tags, nil
	}

	if incomplete, ok := api.IsIncompleteTagList(err); ok {
		return incomplete.Tags, err
	}

	return nil, fmt.Errorf("failed to get tags from remote registry for %q: %s", imageURL, err)
}

func (v *Version) setRetained(imageURL string, tags []api.ImageTag) {
	if len(tags) == 0 {
		return
	}

	v.retainedMu.Lock()
	defer v.retainedMu.Unlock()
	if v.retained == nil {
		v.retained = make(map[string][]api.ImageTag)
	}
	v.retained[imageURL] = tags
}

func (v *Version) getRetained(imageURL string) ([]api.ImageTag, bool) {
	v.retainedMu.Lock()
	defer v.retainedMu.Unlock()

	tags, ok := v.retained[imageURL]
	if !ok || len(tags) == 0 {
		return nil, false
	}

	return tags, true
}

// latestTag selects the latest tag from tags according to opts.
//
// The returned tag is a copy, so callers that annotate it (for example with an
// updated SHA) never mutate the cached or retained candidate set.
func latestTag(imageURL string, opts *api.Options, tags []api.ImageTag) (*api.ImageTag, error) {
	var (
		tag *api.ImageTag
		err error
	)

	// If UseSHA then return early
	if opts.UseSHA {
		tag, err = latestSHA(opts, tags)
		if err != nil {
			return nil, err
		}

		if tag == nil {
			return nil, versionerrors.NewVersionErrorNotFound(
				"%s: failed to find latest image based on SHA", imageURL)
		}
	} else {
		tag, err = latestSemver(opts, tags)
		if err != nil {
			return nil, err
		}

		if tag == nil {
			optsBytes, _ := json.Marshal(opts)
			return nil, versionerrors.NewVersionErrorNotFound(
				"%s: no tags found with these option constraints: %s",
				imageURL, optsBytes)
		}
	}

	selected := *tag
	return &selected, err
}

// ResolveSHAToTag resolves a SHA to a tag if possible.
//
// If the tag listing could not be completed, the resolution is made against the
// retained/confirmed candidates and the returned error wraps
// api.ErrIncompleteTagList so the caller knows the answer may be incomplete.
func (v *Version) ResolveSHAToTag(ctx context.Context, imageURL string, imageSHA string) (string, error) {
	tags, err := v.candidateTags(ctx, imageURL)
	// A resolution against a retained set may be stale but is still useful to
	// explain the current state; surface the incompleteness to the caller.
	if _, ok := api.IsIncompleteTagList(err); !ok && err != nil {
		return "", err
	}

	for i := range tags {
		if tags[i].MatchesSHA(imageSHA) {
			return tags[i].Tag, err
		}
	}

	return "", err
}

// Fetch returns the given image tags for a given image URL.
//
// A successful result always reflects a complete listing. If the listing could
// not be completed, Fetch returns the confirmed tags together with an error
// wrapping api.ErrIncompleteTagList, so callers can still use the tags to
// explain the current state while seeing that the query did not finish.
func (v *Version) Fetch(ctx context.Context, imageURL string, _ *api.Options) (interface{}, error) {
	tags, err := v.fetchTagsBestEffort(ctx, imageURL)
	if err != nil {
		return tags, err
	}

	// Record the complete listing so later incomplete rounds can fall back to
	// it, mirroring the cached path used by the selection methods.
	v.setRetained(imageURL, tags)

	return tags, nil
}

// CurrentImage returns the upstream tag that matches the running image, used
// for the availability and timestamp metrics. It resolves against the same
// candidate set as version selection: the complete listing on success, or the
// retained/confirmed tags (with an error wrapping api.ErrIncompleteTagList) if
// this round of querying did not finish.
func (v *Version) CurrentImage(ctx context.Context, imageURL, imageSHA, imageTag string) (*api.ImageTag, error) {
	tags, err := v.candidateTags(ctx, imageURL)
	// A retained set may be used to explain the current state, but the
	// incompleteness must still be reported.
	if _, ok := api.IsIncompleteTagList(err); !ok && err != nil {
		return nil, err
	}

	// Prefer an exact digest (SHA) match; fall back to a tag match so that
	// manifest-list images (whose running platform SHA may not appear in the
	// tag list) are still recognised as present upstream.
	var tagMatch *api.ImageTag
	for i := range tags {
		if tags[i].SHA == imageSHA {
			return &tags[i], err
		}
		for _, child := range tags[i].Children {
			if child.SHA == imageSHA {
				return child, err
			}
		}
		if tagMatch == nil && imageTag != "" && tags[i].Tag == imageTag {
			tagMatch = &tags[i]
		}
	}
	return tagMatch, err // nil == not found in the candidate set
}
