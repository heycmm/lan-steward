//go:build cgo

// Package session confirms time over consecutive application reports.
package session

/*
#cgo CFLAGS: -std=c17
#include "session.h"
*/
import "C"

import (
	"errors"
	"unsafe"
)

// History belongs to one policy and device. Reset to its zero value on
// invalid observations, identity or policy changes, rest and daily rollover.
type History struct{ state C.ls_history }

func Available() bool { return true }

// Step closes a complete interval, including quiet intervals with no hits.
// IDs must be distinct positive values. A confirmed burst can settle up to
// three intervals at once. Invalid input returns unchanged history.
func Step(h History, seconds int64, hits []int64) (next History, added int64, err error) {
	ids := (*C.int64_t)(unsafe.Pointer(unsafe.SliceData(hits)))
	result := C.ls_step(h.state, C.int64_t(seconds), ids, C.size_t(len(hits)))
	switch result.error {
	case C.LS_OK:
		return History{state: result.next}, int64(result.added), nil
	case C.LS_SECONDS:
		return h, 0, errors.New("session interval must be 1 to 90 seconds")
	case C.LS_COUNT:
		return h, 0, errors.New("session interval must contain at most 500 application IDs")
	case C.LS_ID:
		return h, 0, errors.New("session application ID must be positive")
	case C.LS_DUPLICATE:
		return h, 0, errors.New("duplicate session application ID")
	default:
		return h, 0, errors.New("unknown session engine result")
	}
}
