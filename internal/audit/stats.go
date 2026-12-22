package audit

import "time"

// Stats is how the export of Tapas's audit rows stands.
type Stats struct {
	Rows     int64     // waiting
	Oldest   time.Time // of the rows waiting; zero when Rows is 0
	SetAside int64
	Refused  int // refused by the pipeline in a row since the last event accepted
}
