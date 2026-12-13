package domain

import "time"

// CommentTargetKind says what a comment thread is attached to.
type CommentTargetKind string

// Comment target kinds.
const (
	// CommentOnDataPoint is one metric cell: metric × subject × period.
	CommentOnDataPoint CommentTargetKind = "data_point"
	// CommentOnMetric is a metric across every subject and period.
	CommentOnMetric CommentTargetKind = "metric"
	// CommentOnPeriod is a period of the scorecard, as the close board shows it.
	CommentOnPeriod CommentTargetKind = "period"
	// CommentOnReport is the monthly report of a month.
	CommentOnReport CommentTargetKind = "report"
)

// CommentTarget names what a thread is about, within one scorecard. Only
// the fields its Kind uses are set: a data point uses MetricKey, SubjectID
// and Period; a metric MetricKey; a period and a report Period.
type CommentTarget struct {
	Kind      CommentTargetKind `json:"kind"`
	MetricKey string            `json:"metricKey,omitempty"`
	SubjectID string            `json:"subjectId,omitempty"`
	Period    string            `json:"period,omitempty"`
}

// Comment limits. A thread is one store item, so these keep it well under
// the item size limit of the table store.
const (
	MaxCommentRunes      = 1000
	MaxThreadComments    = 60
	MaxCommentMentions   = 10
	CommentDueDateLayout = "2006-01-02"
)

// Comment is one message of a thread. Text is plain text, never markup.
type Comment struct {
	ID         string    `json:"id"`
	AuthorID   string    `json:"authorId"`
	AuthorName string    `json:"authorName"`
	Text       string    `json:"text"`
	Mentions   []string  `json:"mentions"` // user IDs of members of the tenant
	CreatedAt  time.Time `json:"createdAt"`
}

// CommentThread is a live discussion on one target of a scorecard. It is
// separate from the legacy workbook notes, which are read-only and not part
// of any thread. Comments[0] opens the thread.
type CommentThread struct {
	ID          string        `json:"id"`
	ScorecardID string        `json:"scorecardId"`
	Target      CommentTarget `json:"target"`
	Comments    []Comment     `json:"comments"`
	// AssigneeID is the member the thread is assigned to, "" when none. DueDate
	// is "YYYY-MM-DD", "" when none; it is only set with an assignee.
	AssigneeID string     `json:"assigneeId,omitempty"`
	DueDate    string     `json:"dueDate,omitempty"`
	Resolved   bool       `json:"resolved"`
	ResolvedBy string     `json:"resolvedBy,omitempty"`
	ResolvedAt *time.Time `json:"resolvedAt,omitempty"`
	CreatedBy  string     `json:"createdBy"`
	CreatedAt  time.Time  `json:"createdAt"`
	UpdatedAt  time.Time  `json:"updatedAt"`
	Revision   int        `json:"-"`
}

// Clone returns t with its slices copied.
func (t CommentThread) Clone() CommentThread {
	cs := make([]Comment, len(t.Comments))
	for i, c := range t.Comments {
		c.Mentions = append([]string{}, c.Mentions...)
		cs[i] = c
	}
	t.Comments = cs
	if t.ResolvedAt != nil {
		at := *t.ResolvedAt
		t.ResolvedAt = &at
	}
	return t
}
