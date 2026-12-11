package service

import (
	"context"
	"errors"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/percona/pds/adapter/internal/engine"
	"github.com/percona/pds/adapter/internal/sixtainputs"
)

// sixtaSeriesColumns are the series an alert read sends, in column order. They
// are the charts of the Metrics tab, read the way it reads them.
var sixtaSeriesColumns = []struct {
	kind   MetricKind
	column string
}{
	{MetricCPU, "cpu_percent"},
	{MetricMemory, "memory_percent"},
	{MetricConnections, "connections"},
	{MetricReplicationLag, "replication_lag_seconds"},
	{MetricDisk, "storage_percent"},
}

// SixtaSeries reads the last hour of a database's monitoring series at the
// Metrics tab's one minute step and returns it as the tabular output of an alert
// read. Monitoring that is not there, has no target for the database, or cannot
// be read is an output status, so the read goes on with the symptom alone. The
// reason is a fixed sentence: nothing PMM said is kept. A monitoring that failed
// also returns the cause, for the caller to log.
func (m *Metrics) SixtaSeries(ctx context.Context, item engine.Instance) (sixtainputs.Output, error) {
	out := sixtainputs.Output{Name: sixtainputs.OutputMetricSeries}

	snapshot, err := m.ForDatabase(ctx, MetricsRequest{
		Database: item.Name, Namespace: item.Namespace, Engine: item.Engine, Window: MetricWindowHour,
	})
	switch {
	case errors.Is(err, ErrInvalidMetricTarget):
		out.Status, out.Reason = sixtainputs.StatusUnavailable, "Monitoring cannot be asked about this database."

		return out, nil
	case err != nil:
		out.Status, out.Reason = sixtainputs.StatusError, "Monitoring could not be read."

		return out, err
	case snapshot.Pending || len(snapshot.Series) == 0:
		out.Status, out.Reason = sixtainputs.StatusUnavailable, "Monitoring has no readings for this database."

		return out, nil
	}

	out.Status, out.Text = sixtainputs.StatusOK, sixtaSeriesTable(snapshot.Series)

	return out, nil
}

// sixtaSeriesTable is a header row and one row for each minute any series has a
// point at. A series with no point at a minute leaves its cell empty, and a
// series that is pending has an empty column.
func sixtaSeriesTable(series []MetricSeries) string {
	byKind := make(map[MetricKind]map[int64]float64, len(series))
	minutes := map[int64]struct{}{}
	for _, s := range series {
		points := make(map[int64]float64, len(s.Points))
		for _, p := range s.Points {
			at := p.At.Unix()
			points[at] = p.Value
			minutes[at] = struct{}{}
		}
		byKind[s.Kind] = points
	}

	ordered := make([]int64, 0, len(minutes))
	for at := range minutes {
		ordered = append(ordered, at)
	}
	sort.Slice(ordered, func(i, j int) bool { return ordered[i] < ordered[j] })

	var table strings.Builder
	table.WriteString("time")
	for _, c := range sixtaSeriesColumns {
		table.WriteString("\t" + c.column)
	}
	table.WriteString("\n")

	for _, at := range ordered {
		table.WriteString(time.Unix(at, 0).UTC().Format(time.RFC3339))
		for _, c := range sixtaSeriesColumns {
			table.WriteString("\t")
			if value, ok := byKind[c.kind][at]; ok {
				table.WriteString(strconv.FormatFloat(value, 'f', 2, 64))
			}
		}
		table.WriteString("\n")
	}

	return table.String()
}
