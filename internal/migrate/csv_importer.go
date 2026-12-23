package migrate

import (
	"context"
	"errors"
	"io"
	"log/slog"

	"github.com/vavallee/bindery/internal/db"
	"github.com/vavallee/bindery/internal/jobs"
	"github.com/vavallee/bindery/internal/metadata"
	"github.com/vavallee/bindery/internal/models"
)

// ErrCSVRunning is returned when an author list is already being imported;
// only one runs at a time.
var ErrCSVRunning = errors.New("an author list import is already running")

// CSVStatus is the poll shape of a user's author list import. Total and Done
// count the rows in the file.
type CSVStatus struct {
	JobState
	// Result is set once the run has ended, also after a cancel or a failure,
	// since authors are added as the run goes.
	Result *Result `json:"result,omitempty"`
	// Error says why a failed run stopped.
	Error string `json:"error,omitempty"`
}

type csvOutcome struct {
	result *Result
	reason string
}

// CSVImporter runs the author list CSV import in the background (#4427), so it
// no longer stops when the browser or a proxy gives up on the upload.
type CSVImporter struct {
	authors  *db.AuthorRepo
	settings *db.SettingsRepo
	meta     *metadata.Aggregator
	onAdded  func(*models.Author)
	jobs     *userJobs[csvOutcome]
}

// NewCSVImporter wires what ImportCSVAuthors needs.
func NewCSVImporter(authors *db.AuthorRepo, settings *db.SettingsRepo, meta *metadata.Aggregator, onAdded func(*models.Author)) *CSVImporter {
	return &CSVImporter{
		authors: authors, settings: settings, meta: meta, onAdded: onAdded,
		jobs: newUserJobs[csvOutcome]("csv-author-import"),
	}
}

// WithJobs runs imports on g, which stops and drains them on shutdown.
func (imp *CSVImporter) WithJobs(g *jobs.Group) *CSVImporter {
	imp.jobs.group = g
	return imp
}

// Start parses reader before returning, so a malformed file is reported to the
// caller, then imports the rows in the background as userID's job. ctx must
// outlive the request that started it (pass context.WithoutCancel); the run
// stops on Cancel or shutdown. Returns ErrCSVRunning while any import is
// running.
func (imp *CSVImporter) Start(ctx context.Context, userID int64, reader io.Reader) error {
	rows, err := parseCSVRows(reader)
	if err != nil {
		return err
	}
	started := imp.jobs.start(ctx, userID, len(rows), func(ctx context.Context, progress func(int)) (csvOutcome, string) {
		res, err := importCSVRows(ctx, rows, imp.authors, imp.settings, imp.meta, imp.onAdded, progress)
		switch {
		case ctx.Err() != nil:
			return csvOutcome{result: res}, JobCancelled
		case err == nil:
			return csvOutcome{result: res}, JobCompleted
		}
		slog.Warn("csv import: stopped", "error", err)
		// A provider hold is written by Bindery for the user to read.
		// Anything else stays in the log.
		reason := "the import stopped on a server error"
		if metadata.ProviderHold(err) != nil {
			reason = err.Error()
		}
		return csvOutcome{result: res, reason: reason}, JobFailed
	})
	if !started {
		return ErrCSVRunning
	}
	return nil
}

// Status returns userID's job, or an idle status when there is none.
func (imp *CSVImporter) Status(userID int64) CSVStatus {
	state, out := imp.jobs.status(userID)
	return CSVStatus{JobState: state, Result: out.result, Error: out.reason}
}

// Cancel stops userID's running import. Authors already added stay.
func (imp *CSVImporter) Cancel(userID int64) { imp.jobs.stop(userID) }

// Dismiss forgets userID's finished import.
func (imp *CSVImporter) Dismiss(userID int64) { imp.jobs.discard(userID) }

// CancelOthers stops an import another user is running, since it holds up
// everyone else's.
func (imp *CSVImporter) CancelOthers(userID int64) { imp.jobs.stopOthers(userID) }
