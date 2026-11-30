package quay

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"github.com/jetstack/version-checker/pkg/api"
)

// pager is used for implementing the paging mechanism for fetching image tags.
type pager struct {
	*Client

	repo, image string

	tags []api.ImageTag
	errs []error
	wg   sync.WaitGroup

	mu sync.Mutex
}

func (c *Client) newPager(repo, image string) *pager {
	return &pager{
		Client: c,
		repo:   repo,
		image:  image,
	}
}

func (p *pager) fetchTags(ctx context.Context) error {
	var (
		page          = 1
		hasAdditional = true
		err           error
	)

	// Need to set a fair page limit to handle some registries
	for hasAdditional && page < 60 {
		// Fetch all image tags in this page
		hasAdditional, err = p.fetchTagsPaged(ctx, page)
		if err != nil {
			// Stop paging, but let the manifests fetched from earlier pages
			// finish so their tags can still explain the current state.
			p.wg.Wait()
			confirmed := api.DedupeTags(p.tags)
			return api.NewIncompleteTagListError(confirmed, err)
		}

		page++
	}

	p.wg.Wait()

	p.mu.Lock()
	defer p.mu.Unlock()

	// Hitting the page cap while the registry still reports more pages means the
	// listing was truncated, so it is not the complete set.
	if hasAdditional && page >= 60 {
		return api.NewIncompleteTagListError(api.DedupeTags(p.tags),
			fmt.Errorf("stopped after %d pages with more tags remaining", page))
	}

	// A tag whose manifest could not be fetched is dropped from the confirmed
	// set, so the listing is not complete: report it rather than silently
	// presenting a smaller candidate set as final.
	if len(p.errs) > 0 {
		return api.NewIncompleteTagListError(api.DedupeTags(p.tags), errors.Join(p.errs...))
	}

	return nil
}

// fetchTagsPaged will return the image tags from a given page number, as well
// as if there are more pages.
func (p *pager) fetchTagsPaged(ctx context.Context, page int) (bool, error) {
	select {
	case <-ctx.Done():
		return false, ctx.Err()
	default:
	}

	url := fmt.Sprintf(tagURL, p.repo, p.image, page)
	var resp responseTag
	if err := p.makeRequest(ctx, url, &resp); err != nil {
		return false, err
	}

	sem := make(chan struct{}, 10) // limit concurrent fetches
	p.wg.Add(len(resp.Tags))

	for _, tag := range resp.Tags {
		go func(tag responseTagItem) {
			defer p.wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()

			imageTag, err := p.fetchImageManifest(ctx, p.repo, p.image, &tag)

			p.mu.Lock()
			defer p.mu.Unlock()

			if err != nil {
				p.errs = append(p.errs, err)
				return
			}

			p.tags = append(p.tags, *imageTag)
		}(tag)
	}

	return resp.HasAdditional, nil
}
