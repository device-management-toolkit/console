package entity_test

import (
	"sort"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/device-management-toolkit/console/internal/entity"
)

func TestTimestamp(t *testing.T) {
	t.Parallel()

	base := time.Date(2026, 12, 1, 10, 0, 0, 0, time.FixedZone("MST", -7*60*60))

	t.Run("is UTC and fixed width", func(t *testing.T) {
		t.Parallel()

		require.Equal(t, "2026-12-01T17:00:00.000000000Z", entity.Timestamp(base))
		require.Equal(t, "2026-12-01T17:00:00.100000000Z", entity.Timestamp(base.Add(100*time.Millisecond)))
	})

	t.Run("sorts as text in time order", func(t *testing.T) {
		t.Parallel()

		times := []time.Time{base, base.Add(100 * time.Millisecond), base.Add(time.Second), base.Add(1500 * time.Millisecond)}

		got := make([]string, 0, len(times))
		for _, tm := range times {
			got = append(got, entity.Timestamp(tm))
		}

		sorted := append([]string(nil), got...)
		sort.Strings(sorted)

		require.Equal(t, []string{got[0], got[1], got[2], got[3]}, sorted)
	})

	t.Run("still parses as RFC 3339", func(t *testing.T) {
		t.Parallel()

		parsed, err := time.Parse(time.RFC3339Nano, entity.Timestamp(base))
		require.NoError(t, err)
		require.True(t, parsed.Equal(base))
	})
}
