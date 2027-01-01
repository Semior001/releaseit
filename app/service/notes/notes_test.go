package notes

import (
	"context"
	"embed"
	"regexp"
	"testing"
	"time"

	"github.com/Semior001/releaseit/app/git"
	"github.com/Semior001/releaseit/app/service/eval"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

//go:embed testdata
var tdfs embed.FS

func testData(t *testing.T, key string) string {
	b, err := tdfs.ReadFile("testdata/" + key)
	require.NoError(t, err)
	return string(b)
}

func TestBuilder_Build(t *testing.T) {
	tm := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)

	svc, err := NewBuilder(Config{
		Categories: []CategoryConfig{
			{
				Title:    "Features",
				Labels:   []string{"feature"},
				BranchRe: regexp.MustCompile(`^feature/`),
			},
			{Title: "Bug fixes", Labels: []string{"bug"}},
		},
		SortField:    "-number",
		Template:     testData(t, "release-notes.gotmpl"),
		UnusedTitle:  "Unused",
		IgnoreLabels: []string{"ignore"},
	}, &eval.Evaluator{}, map[string]string{"foo": "bar"})
	require.NoError(t, err)

	svc.now = func() time.Time { return tm }

	req := BuildRequest{
		From: "123", To: "456",
		ClosedPRs: []git.PullRequest{
			{
				Number:       2,
				Title:        "Add feature 2",
				ClosedAt:     tm,
				Author:       git.User{Username: "user2"},
				URL:          "url2",
				SourceBranch: "feat/feature-2",
				Labels:       []string{"feature"},
			},
			{
				Number:       1,
				Title:        "Fix bug 1",
				ClosedAt:     tm,
				Author:       git.User{Username: "user1"},
				URL:          "url1",
				SourceBranch: "fix/bug-1",
				Labels:       []string{"bug"},
			},
			{
				Number:       3,
				Title:        "Add feature 1",
				ClosedAt:     tm,
				Author:       git.User{Username: "user3"},
				URL:          "url3",
				SourceBranch: "feat/feature-1",
				Labels:       []string{"feature"},
			},
			{
				Number:       5,
				Title:        "Add feature 3",
				ClosedAt:     tm,
				Author:       git.User{Username: "user5"},
				URL:          "url5",
				SourceBranch: "blah/feature-3",
				Labels:       nil,
			},
			{
				Number:         7,
				Title:          "Ignore me",
				Body:           "ignore",
				Author:         git.User{Username: "user7"},
				Labels:         []string{"ignore"},
				ClosedAt:       tm,
				SourceBranch:   "feature/blah",
				URL:            "url7",
				ReceivedBySHAs: []string{"123"},
			},
		},
	}

	txt, err := svc.Build(context.Background(), req)
	require.NoError(t, err)

	assert.Equal(t, testData(t, "release-notes.txt"), txt)
}

func TestBuilder_Build_MatchPriority(t *testing.T) {
	tmpl := `{{range .Categories}}{{.Title}}:{{range .PRs}} #{{.Number}}{{end}}{{range .Commits}} @{{.SHA}}{{end}}
{{end}}`
	categories := []CategoryConfig{
		{
			Title:       "Features",
			Labels:      []string{"feature"},
			BranchRe:    regexp.MustCompile(`^feature/`),
			CommitMsgRe: regexp.MustCompile(`^feat:`),
		},
		{
			Title:    "Fixes",
			Labels:   []string{"bug"},
			BranchRe: regexp.MustCompile(`^fix/`),
		},
		{
			Title:    "Chores",
			Labels:   []string{"chore"},
			BranchRe: regexp.MustCompile(`^feature/chore-`),
		},
	}

	prs := []git.PullRequest{
		// Matches Features by label, Fixes by branch.
		{Number: 1, SourceBranch: "fix/dual", Labels: []string{"feature"}, ReceivedBySHAs: []string{"c1"}},
		// Matches Features and Fixes by label only (no branch match).
		{Number: 2, SourceBranch: "other/multi-label", Labels: []string{"bug", "feature"}},
		// Matches Features and Chores by branch only (no label match).
		{Number: 3, SourceBranch: "feature/chore-deps"},
		// Ignored even though it matches both branch and label.
		{Number: 4, SourceBranch: "feature/ignored", Labels: []string{"ignore", "bug"}},
		// Unmatched -> Unused.
		{Number: 5, SourceBranch: "docs/readme"},
	}
	commits := []git.Commit{
		{SHA: "c1", Message: "feat: covered by pr 1"},
		{SHA: "c2", Message: "feat: standalone commit"},
	}

	tests := []struct {
		name     string
		priority MatchPriority
		want     string
	}{
		{
			name:     "default uses branch priority",
			priority: "",
			want:     "Features: #2 #3 @c2\nFixes: #1\nChores:\nUnused: #5\n",
		},
		{
			name:     "branch priority",
			priority: MatchPriorityBranch,
			want:     "Features: #2 #3 @c2\nFixes: #1\nChores:\nUnused: #5\n",
		},
		{
			name:     "labels priority",
			priority: MatchPriorityLabels,
			want:     "Features: #1 #2 #3 @c2\nFixes:\nChores:\nUnused: #5\n",
		},
		{
			name:     "none allows multiple categories",
			priority: MatchPriorityNone,
			want:     "Features: #1 #2 #3 @c2\nFixes: #1 #2\nChores: #3\nUnused: #5\n",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			svc, err := NewBuilder(Config{
				Categories:    categories,
				MatchPriority: tt.priority,
				Template:      tmpl,
				UnusedTitle:   "Unused",
				IgnoreLabels:  []string{"ignore"},
			}, &eval.Evaluator{}, nil)
			require.NoError(t, err)

			txt, err := svc.Build(context.Background(), BuildRequest{
				ClosedPRs: prs,
				Commits:   commits,
			})
			require.NoError(t, err)
			assert.Equal(t, tt.want, txt)
		})
	}
}

func TestBuilder_sortPRs(t *testing.T) {
	tm := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	tests := []struct {
		name  string
		field string
		prs   []git.PullRequest
		want  []git.PullRequest
	}{
		{
			name:  "sort by number",
			field: "number",
			prs:   []git.PullRequest{{Number: 2}, {Number: 1}},
			want:  []git.PullRequest{{Number: 1}, {Number: 2}},
		},
		{
			name:  "sort by number desc",
			field: "-number",
			prs:   []git.PullRequest{{Number: 1}, {Number: 2}},
			want:  []git.PullRequest{{Number: 2}, {Number: 1}},
		},
		{
			name:  "sort by title",
			field: "title",
			prs:   []git.PullRequest{{Title: "b"}, {Title: "a"}},
			want:  []git.PullRequest{{Title: "a"}, {Title: "b"}},
		},
		{
			name:  "sort by title desc",
			field: "-title",
			prs:   []git.PullRequest{{Title: "a"}, {Title: "b"}},
			want:  []git.PullRequest{{Title: "b"}, {Title: "a"}},
		},
		{
			name:  "sort by closed at",
			field: "closed",
			prs:   []git.PullRequest{{ClosedAt: tm.Add(time.Hour)}, {ClosedAt: tm}},
			want:  []git.PullRequest{{ClosedAt: tm}, {ClosedAt: tm.Add(time.Hour)}},
		},
		{
			name:  "sort by closed at desc",
			field: "-closed",
			prs:   []git.PullRequest{{ClosedAt: tm}, {ClosedAt: tm.Add(time.Hour)}},
			want:  []git.PullRequest{{ClosedAt: tm.Add(time.Hour)}, {ClosedAt: tm}},
		},
		{
			name:  "sort by author",
			field: "author",
			prs: []git.PullRequest{
				{Author: git.User{Username: "author2"}, Number: 2},
				{Author: git.User{Username: "author2"}, Number: 1},
				{Author: git.User{Username: "author1"}},
			},
			want: []git.PullRequest{
				{Author: git.User{Username: "author1"}},
				{Author: git.User{Username: "author2"}, Number: 1},
				{Author: git.User{Username: "author2"}, Number: 2},
			},
		},
		{
			name:  "sort by author desc",
			field: "-author",
			prs: []git.PullRequest{
				{Author: git.User{Username: "author1"}},
				{Author: git.User{Username: "author2"}, Number: 2},
				{Author: git.User{Username: "author2"}, Number: 1},
			},
			want: []git.PullRequest{
				{Author: git.User{Username: "author2"}, Number: 1},
				{Author: git.User{Username: "author2"}, Number: 2},
				{Author: git.User{Username: "author1"}},
			},
		},
		{
			name:  "default",
			field: "",
			prs:   []git.PullRequest{{Number: 2}, {Number: 1}},
			want:  []git.PullRequest{{Number: 1}, {Number: 2}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			(&Builder{Config: Config{SortField: tt.field}}).sortPRs(tt.prs)
			assert.Equal(t, tt.want, tt.prs)
		})
	}
}
