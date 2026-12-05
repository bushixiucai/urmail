package handlers

import (
	"time"

	"github.com/bushixiucai/urmail/internal/timeutil"
)

func microTime(v int64) time.Time {
	return timeutil.FromMicro(v).UTC()
}

func microTimePtr(v int64) *time.Time {
	if v == 0 {
		return nil
	}
	t := timeutil.FromMicro(v).UTC()
	return &t
}
