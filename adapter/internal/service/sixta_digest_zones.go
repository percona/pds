package service

import (
	"strings"
	"time"
)

// awsRegionZones is the time zone of the city each AWS region is in, which is
// where the people who read a digest at 09:00 are likely to be. A region that
// is not here, such as one AWS opens after this list was written, reads in UTC.
var awsRegionZones = map[string]string{
	"af-south-1":     "Africa/Johannesburg",
	"ap-east-1":      "Asia/Hong_Kong",
	"ap-east-2":      "Asia/Taipei",
	"ap-northeast-1": "Asia/Tokyo",
	"ap-northeast-2": "Asia/Seoul",
	"ap-northeast-3": "Asia/Tokyo",
	"ap-south-1":     "Asia/Kolkata",
	"ap-south-2":     "Asia/Kolkata",
	"ap-southeast-1": "Asia/Singapore",
	"ap-southeast-2": "Australia/Sydney",
	"ap-southeast-3": "Asia/Jakarta",
	"ap-southeast-4": "Australia/Melbourne",
	"ap-southeast-5": "Asia/Kuala_Lumpur",
	"ap-southeast-6": "Pacific/Auckland",
	"ap-southeast-7": "Asia/Bangkok",
	"ca-central-1":   "America/Toronto",
	"ca-west-1":      "America/Edmonton",
	"eu-central-1":   "Europe/Berlin",
	"eu-central-2":   "Europe/Zurich",
	"eu-north-1":     "Europe/Stockholm",
	"eu-south-1":     "Europe/Rome",
	"eu-south-2":     "Europe/Madrid",
	"eu-west-1":      "Europe/Dublin",
	"eu-west-2":      "Europe/London",
	"eu-west-3":      "Europe/Paris",
	"il-central-1":   "Asia/Jerusalem",
	"me-central-1":   "Asia/Dubai",
	"me-south-1":     "Asia/Bahrain",
	"mx-central-1":   "America/Mexico_City",
	"sa-east-1":      "America/Sao_Paulo",
	"us-east-1":      "America/New_York",
	"us-east-2":      "America/New_York",
	"us-gov-east-1":  "America/New_York",
	"us-gov-west-1":  "America/Los_Angeles",
	"us-west-1":      "America/Los_Angeles",
	"us-west-2":      "America/Los_Angeles",
}

// SixtaDigestZone is the time zone the daily digest of an environment in an AWS
// region runs in: the zone of the region's city, and UTC when the region is
// blank, unknown or its zone cannot be loaded here. An environment PDS did not
// create has no region and so reads in UTC.
func SixtaDigestZone(region string) *time.Location {
	if name, ok := awsRegionZones[strings.ToLower(strings.TrimSpace(region))]; ok {
		if zone, err := time.LoadLocation(name); err == nil {
			return zone
		}
	}

	return time.UTC
}
