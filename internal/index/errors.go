package index

import "errors"

// ErrNotFound reports that a requested file is not present in the index.
var ErrNotFound = errors.New("index: not found")
