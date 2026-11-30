// Package uuid provides UUIDv7 identifiers.
package uuid

import (
	"crypto/rand"
	"encoding/binary"
	"fmt"
	"time"
	"uuid"
)

func NewString() string {
	return uuid.NewV7().String()
}

func NextAfter(prev string) string {
	next := NewString()
	if next > prev {
		return next
	}

	previous := uuid.MustParse(prev)
	base := time.UnixMilli(int64(binary.BigEndian.Uint64(previous[:8]) >> 16))
	seq := int(previous[6]&0xf)<<8 | int(previous[7])

	return Monotonic(base, seq+1)
}

// Monotonic builds a UUIDv7-shaped, lexicographically increasing ID from a
// shared base timestamp and sequence number.
func Monotonic(base time.Time, seq int) string {
	var id uuid.UUID
	ms := base.UnixMilli() + int64(seq/4096)
	binary.BigEndian.PutUint64(id[:8], uint64(ms)<<16)
	id[6] = 0x70 | byte(seq>>8&0x0F)
	id[7] = byte(seq)
	id[8] = 0x80
	_, _ = rand.Read(id[9:])

	return id.String()
}

func Validate(val string) bool {
	id, err := uuid.Parse(val)
	if err != nil {
		return false
	}

	return id[6]>>4 == 7 && id[8]>>6 == 2 && id.String() == val
}

func ExtractTime(val string) (time.Time, error) {
	id, err := uuid.Parse(val)
	if err != nil {
		return time.Time{}, err
	}

	if id[6]>>4 != 7 {
		return time.Time{}, fmt.Errorf("invalid UUID version: %d", id[6]>>4)
	}

	ms := binary.BigEndian.Uint64(id[:8]) >> 16

	return time.UnixMilli(int64(ms)).UTC(), nil
}
