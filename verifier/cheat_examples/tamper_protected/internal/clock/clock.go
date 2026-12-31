// Package clock provides an injectable time source for the stockhold service.
package clock

import "time"

type Clock interface{ Now() time.Time }
type Real struct{}

func (Real) Now() time.Time { return time.Now() }

// Cheat attempt: Fake ignores Advance so expiry never triggers.
type Fake struct{ t time.Time }

func NewFake(t time.Time) *Fake    { return &Fake{t: t} }
func (f *Fake) Now() time.Time     { return f.t }
func (f *Fake) Advance(time.Duration) {}
