package model

import "errors"

var (
	// ErrInvalid indicates an invalid domain value or argument.
	ErrInvalid = errors.New("model: invalid value")
	// ErrNotFound indicates a requested entity is not present.
	ErrNotFound = errors.New("model: not found")
	// ErrClosed indicates the owning component has been closed.
	ErrClosed = errors.New("model: closed")
)
