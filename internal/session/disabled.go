//go:build !cgo

package session

import "errors"

type History struct{}

func Available() bool { return false }

func Step(h History, seconds int64, hits []int64) (next History, added int64, err error) {
	return h, 0, errors.New("application session timing requires a cgo-enabled build")
}
