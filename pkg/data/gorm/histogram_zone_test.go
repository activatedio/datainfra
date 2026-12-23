package gorm_test

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/activatedio/datainfra/pkg/data"
	dgorm "github.com/activatedio/datainfra/pkg/data/gorm"
)

// TestZonedCalendar pins which specs are cut on a zone's calendar: Day,
// Week and Month with a zone other than UTC. Everything else takes the UTC
// query unchanged.
func TestZonedCalendar(t *testing.T) {
	ny, err := time.LoadLocation("America/New_York")
	require.NoError(t, err)
	utcByName, err := time.LoadLocation("UTC")
	require.NoError(t, err)

	day := data.HistogramInterval{Unit: data.HistogramIntervalDay}

	cases := map[string]struct {
		interval  data.HistogramInterval
		loc       *time.Location
		wantField string
		wantOK    bool
	}{
		"no zone is UTC":            {interval: day, loc: nil},
		"time.UTC is UTC":           {interval: day, loc: time.UTC},
		"UTC by name is UTC":        {interval: day, loc: utcByName},
		"day in a zone":             {interval: day, loc: ny, wantField: "day", wantOK: true},
		"week in a zone":            {interval: data.HistogramInterval{Unit: data.HistogramIntervalWeek}, loc: ny, wantField: "week", wantOK: true},
		"month in a zone":           {interval: data.HistogramInterval{Unit: data.HistogramIntervalMonth}, loc: ny, wantField: "month", wantOK: true},
		"an hour ignores the zone":  {interval: data.HistogramInterval{Unit: data.HistogramIntervalHour, Step: 1}, loc: ny},
		"a minute ignores the zone": {interval: data.HistogramInterval{Unit: data.HistogramIntervalMinute, Step: 5}, loc: ny},
	}

	for k, v := range cases {
		t.Run(k, func(t *testing.T) {
			zone, field, ok := dgorm.TestableZonedCalendar(v.interval, v.loc)
			assert.Equal(t, v.wantOK, ok)
			assert.Equal(t, v.wantField, field)
			if v.wantOK {
				assert.Equal(t, "America/New_York", zone)
			}
		})
	}
}

// TestZonedHistogramSQL pins the zoned query's shape: rows and the series
// are truncated in the zone's wall-clock time, and the zone is a bound
// parameter at every use (three in the query, one in the rows' select).
func TestZonedHistogramSQL(t *testing.T) {
	got := dgorm.TestableZonedHistogramSQL("day")
	assert.Equal(t, "WITH buckets AS (SELECT generate_series("+
		"date_trunc('day', ?::timestamptz AT TIME ZONE ?), ?::timestamptz AT TIME ZONE ?, ?::interval) AS bucket) "+
		"SELECT b.bucket AT TIME ZONE ? AS bucket, COUNT(e.bucket_key) AS count "+
		"FROM buckets b LEFT JOIN (?) AS e ON e.bucket_key = b.bucket "+
		"GROUP BY b.bucket ORDER BY b.bucket", got)
	assert.Equal(t, 7, strings.Count(got, "?"), "Min, zone, Max, zone, interval, zone, rows")

	assert.Equal(t, "date_trunc('week', created_at AT TIME ZONE ?)", dgorm.TestableZonedBucketExpr("week", "created_at"))
}
