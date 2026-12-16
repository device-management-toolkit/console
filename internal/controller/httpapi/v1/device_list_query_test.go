package v1

import (
	"net/url"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestParseDeviceListQuery(t *testing.T) {
	t.Parallel()

	query, err := parseDeviceListQuery(url.Values{"$orderby": {"amtVersion desc, hostname"}, "$filter": {"lmsInstalled eq false"}})
	require.NoError(t, err)
	require.Len(t, query.Order, 2)
	require.True(t, query.Order[0].Descending)
	require.Equal(t, "hostname", query.Order[1].Field)
	require.NotNil(t, query.Filter)

	for _, values := range []url.Values{
		{"$filter": {"lmsInstalled eq true", "lmsInstalled eq false"}},
		{"$orderby": {"hostname", "guid"}},
		{"$orderby": {""}},
		{"$orderby": {"unknown"}},
		{"$orderby": {"hostname sideways"}},
		{"$orderby": {"hostname,hostname"}},
		{"$orderby": {"hostname; DROP TABLE devices"}},
	} {
		_, err := parseDeviceListQuery(values)
		require.Error(t, err)
	}
}
