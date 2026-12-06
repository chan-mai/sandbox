package apierr

import "errors"

var (
	ErrNotFound   = errors.New("not found")
	ErrConflict   = errors.New("conflict")
	ErrInvalid    = errors.New("invalid request")
	ErrNoCapacity = errors.New("insufficient capacity")
	// ノード未接続
	ErrUnavailable = errors.New("unavailable")
)
