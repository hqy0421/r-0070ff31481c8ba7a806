package fallback

import (
	"context"
	"fmt"
	"time"

	"github.com/jetstack/version-checker/pkg/api"

	"github.com/patrickmn/go-cache"

	"github.com/sirupsen/logrus"
)

// Ensure that we are an ImageClient
var _ api.ImageClient = (*Client)(nil)

type Client struct {
	log       *logrus.Entry
	hostCache *cache.Cache
	clients   []api.ImageClient
}

func New(ctx context.Context, log *logrus.Entry, clients []api.ImageClient) (*Client, error) {
	return &Client{
		clients:   clients,
		hostCache: cache.New(5*time.Hour, 10*time.Hour),
		log:       log.WithField("client", "fallback"),
	}, nil
}

func (c *Client) Name() string {
	return "fallback"
}

func (c *Client) Tags(ctx context.Context, host, repo, image string) (tags []api.ImageTag, err error) {
	var (
		incomplete     api.ImageClient
		incompleteTags []api.ImageTag
		incompleteErr  error
		// skip is a client already queried via the host cache, so the loop
		// below does not ask it a second time in the same round.
		skip api.ImageClient
	)

	recordIncomplete := func(client api.ImageClient, err error) {
		if incomplete != nil {
			return
		}
		if incompleteClient, ok := api.IsIncompleteTagList(err); ok {
			incomplete = client
			incompleteTags = incompleteClient.Tags
			incompleteErr = err
		}
	}

	// Check if we have a cached client for the host.
	if client, found := c.hostCache.Get(host); found {
		c.log.Infof("Found client for host %s in cache", host)
		if client, ok := client.(api.ImageClient); ok {
			skip = client
			if tags, err := client.Tags(ctx, host, repo, image); err == nil {
				return tags, nil
			} else {
				// The cached client did not complete; another client may still
				// produce a complete listing, but its partial result is worth
				// keeping if none do.
				recordIncomplete(client, err)
			}
		} else {
			c.log.Errorf("Unable to fetch from cache for host %s...", host)
		}
	}
	c.log.Debugf("no client for host %s in cache, continuing fallback", host)

	// Try clients, one by one until we have none left. Only a client that
	// returns a complete listing is cached for this host; an incomplete listing
	// is returned to the caller (with its confirmed tags) so the next attempt
	// retries the lookup rather than trusting a partial result.
	for i, client := range c.clients {
		if client == skip {
			continue
		}

		tags, err := client.Tags(ctx, host, repo, image)
		if err == nil {
			c.hostCache.SetDefault(host, client)
			return tags, nil
		}

		recordIncomplete(client, err)

		remaining := len(c.clients) - i - 1
		if remaining == 0 {
			c.log.Infof("failed to lookup via %q, Giving up, no more clients", client.Name())
		} else {
			c.log.Infof("failed to lookup via %q, continuing to search with %v clients remaining", client.Name(), remaining)
		}
	}

	// If a client could only produce a partial listing, pass those tags back to
	// the caller rather than discarding them, while keeping the incompleteness
	// marker so the result is not treated as final.
	if incomplete != nil {
		return incompleteTags, incompleteErr
	}

	// If both clients fail, return an error
	return nil, fmt.Errorf("failed to fetch tags for host: %s, repo: %s, image: %s", host, repo, image)
}

func (c *Client) IsHost(_ string) bool {
	return true
}

// Function only added to match ImageClient Interface
func (c *Client) RepoImageFromPath(path string) (string, string) {
	return "", ""
}
