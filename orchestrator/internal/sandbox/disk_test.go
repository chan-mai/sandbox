package sandbox

import (
	"context"
	"errors"
	"testing"
)

func TestCheckDisk(t *testing.T) {
	m := newGenManager(t)
	_, free, err := diskUsage(m.root)
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		min, need int64
		ok        bool
	}{
		{0, 1 << 62, true},
		{1, 0, true},
		{free, 1 << 30, false},
		{1 << 62, 0, false},
	}
	for _, c := range cases {
		m.opts.MinFreeDisk = c.min
		err := m.checkDisk(c.need)
		if c.ok != (err == nil) || err != nil && !errors.Is(err, ErrNoCapacity) {
			t.Errorf("min %d need %d: %v", c.min, c.need, err)
		}
	}
}

func TestRegisterImageRequiresFreeDisk(t *testing.T) {
	m := newGenManager(t)
	m.opts.MinFreeDisk = 1 << 62
	if _, err := m.registerImage(context.Background(), fakeImage(t, "v1.0.0")); !errors.Is(err, ErrNoCapacity) {
		t.Fatalf("register: %v", err)
	}
}
