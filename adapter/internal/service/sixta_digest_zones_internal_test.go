package service

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestEveryRegionOfTheDigestHasAZoneThatLoads(t *testing.T) {
	for region, name := range awsRegionZones {
		_, err := time.LoadLocation(name)

		assert.NoError(t, err, "%s: %s", region, name)
	}
}

func TestSixtaDigestZoneIsTheRegionsCityAndUTCOtherwise(t *testing.T) {
	winter := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	cases := []struct {
		region string
		offset time.Duration
	}{
		{"eu-central-1", time.Hour},
		{"EU-CENTRAL-1", time.Hour},
		{" us-east-1 ", -5 * time.Hour},
		{"us-west-2", -8 * time.Hour},
		{"ap-northeast-1", 9 * time.Hour},
		{"ap-south-1", 5*time.Hour + 30*time.Minute},
		{"", 0},
		{"mars-north-1", 0},
	}
	for _, c := range cases {
		t.Run(c.region, func(t *testing.T) {
			_, seconds := winter.In(SixtaDigestZone(c.region)).Zone()

			require.Equal(t, c.offset, time.Duration(seconds)*time.Second)
		})
	}
}
