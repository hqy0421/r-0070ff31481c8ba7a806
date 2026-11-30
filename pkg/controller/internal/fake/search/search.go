package search

import (
	"context"
	"time"

	"github.com/jetstack/version-checker/pkg/api"
	"github.com/jetstack/version-checker/pkg/controller/search"
)

var _ search.Searcher = &FakeSearch{}

type FakeSearch struct {
	latestImageF     func() (*api.ImageTag, error)
	resolveSHAToTagF func() (string, error)
	currentImageF    func() (*api.ImageTag, error)
}

func New() *FakeSearch {
	return &FakeSearch{
		latestImageF: func() (*api.ImageTag, error) {
			return nil, nil
		},
		resolveSHAToTagF: func() (string, error) {
			return "", nil
		},
		currentImageF: func() (*api.ImageTag, error) {
			return nil, nil
		},
	}
}

func (f *FakeSearch) With(image *api.ImageTag, err error) *FakeSearch {
	f.latestImageF = func() (*api.ImageTag, error) {
		return image, err
	}
	f.currentImageF = func() (*api.ImageTag, error) {
		return image, err
	}
	return f
}

// WithLatest sets the response of LatestImage only, leaving CurrentImage's
// response untouched. This allows tests to model an incomplete selection round
// where the latest version is retained while the current image lookup differs.
func (f *FakeSearch) WithLatest(image *api.ImageTag, err error) *FakeSearch {
	f.latestImageF = func() (*api.ImageTag, error) {
		return image, err
	}
	return f
}

// WithCurrent sets the response of CurrentImage only.
func (f *FakeSearch) WithCurrent(image *api.ImageTag, err error) *FakeSearch {
	f.currentImageF = func() (*api.ImageTag, error) {
		return image, err
	}
	return f
}

func (f *FakeSearch) LatestImage(context.Context, string, *api.Options) (*api.ImageTag, error) {
	return f.latestImageF()
}

func (f *FakeSearch) ResolveSHAToTag(ctx context.Context, imageURL string, imageSHA string) (string, error) {
	return f.resolveSHAToTagF()
}
func (f *FakeSearch) Run(time.Duration) {
}
func (f *FakeSearch) CurrentImage(ctx context.Context, imageURL, imageSHA, imageTag string) (*api.ImageTag, error) {
	return f.currentImageF()
}
