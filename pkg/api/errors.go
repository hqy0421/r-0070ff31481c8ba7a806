package api

import (
	"errors"
	"fmt"
)

// ErrIncompleteTagList is the sentinel matched (with errors.Is) by errors
// returned when a registry tag listing could not be retrieved in full, for
// example because a later page failed. Any tags returned alongside such an
// error are a partial candidate set and must not be treated as the complete
// set of upstream tags.
var ErrIncompleteTagList = errors.New("incomplete tag list")

// IncompleteTagListError is returned when a tag listing stopped early. It
// carries the tags that were confirmed before the listing was interrupted, so
// callers can still use them to explain the current state while knowing this
// round of querying did not complete.
type IncompleteTagListError struct {
	Tags []ImageTag
	// LatestImage is the version selected from the confirmed tags by the layer
	// that produced this error, when one could be selected. It is nil when the
	// confirmed tags did not yield a candidate (for example because none
	// matched the requested options).
	LatestImage *ImageTag
	Err         error
}

// NewIncompleteTagListError returns an IncompleteTagListError carrying the
// given confirmed tags and cause.
func NewIncompleteTagListError(tags []ImageTag, err error) *IncompleteTagListError {
	return &IncompleteTagListError{Tags: tags, Err: err}
}

func (e *IncompleteTagListError) Error() string {
	if e.Err == nil {
		return fmt.Sprintf("%s: %d tags confirmed", ErrIncompleteTagList, len(e.Tags))
	}

	return fmt.Sprintf("%s: %s (%d tags confirmed)", ErrIncompleteTagList, e.Err, len(e.Tags))
}

// Unwrap exposes the underlying cause, if any.
func (e *IncompleteTagListError) Unwrap() error {
	return e.Err
}

// Is allows errors.Is(err, ErrIncompleteTagList) to match.
func (e *IncompleteTagListError) Is(target error) bool {
	return target == ErrIncompleteTagList
}

// IsIncompleteTagList reports whether err (or any error it wraps) indicates an
// incomplete tag listing, returning the concrete error so callers can access
// the confirmed tags.
func IsIncompleteTagList(err error) (*IncompleteTagListError, bool) {
	var incomplete *IncompleteTagListError
	if errors.As(err, &incomplete) {
		return incomplete, true
	}

	return nil, false
}
