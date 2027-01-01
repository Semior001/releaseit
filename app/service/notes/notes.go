// Package notes wraps engine interfaces with common logic
// unrelated to any particular engine implementation.
package notes

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/Semior001/releaseit/app/git"
	"github.com/Semior001/releaseit/app/service/eval"
	"github.com/samber/lo"
)

// Builder provides methods to form changelog.
type Builder struct {
	Config
	Evaluator *eval.Evaluator
	Extras    map[string]string

	now func() time.Time
}

// NewBuilder creates a new Builder.
func NewBuilder(cfg Config, eval *eval.Evaluator, extras map[string]string) (*Builder, error) {
	svc := &Builder{
		Extras:    extras,
		Evaluator: eval,
		Config:    cfg,
		now:       time.Now,
	}

	return svc, nil
}

// BuildRequest is a request for changelog building.
type BuildRequest struct {
	From      string
	To        string
	ClosedPRs []git.PullRequest
	Commits   []git.Commit
}

// Build builds the changelog for the tag.
func (s *Builder) Build(ctx context.Context, req BuildRequest) (string, error) {
	data := tmplData{
		From:         req.From,
		To:           req.To,
		Date:         s.now(),
		Extras:       s.Extras,
		Total:        len(req.ClosedPRs),
		TotalCommits: len(req.Commits),
	}

	usedPRs := make([]bool, len(req.ClosedPRs))
	usedCommits := make([]bool, len(req.Commits))
	commitIDxBySHA := make(map[string]int, len(req.Commits))
	for i, commit := range req.Commits {
		commitIDxBySHA[commit.SHA] = i
	}

	data.Categories = make([]categoryTmplData, len(s.Categories))
	for i, category := range s.Categories {
		data.Categories[i] = categoryTmplData{Title: category.Title}
	}

	s.assignPRs(req.ClosedPRs, data.Categories, commitIDxBySHA, usedPRs, usedCommits)
	for i := range data.Categories {
		s.sortPRs(data.Categories[i].PRs)
	}

	for categoryIdx, category := range s.Categories {
		if category.CommitMsgRe == nil {
			continue
		}

		for idx, commit := range req.Commits {
			if usedCommits[idx] {
				continue
			}

			if !category.CommitMsgRe.MatchString(commit.Message) {
				continue
			}

			usedCommits[idx] = true
			data.Categories[categoryIdx].Commits = append(data.Categories[categoryIdx].Commits, commit)
		}
	}

	if s.UnusedTitle != "" {
		category := categoryTmplData{Title: s.UnusedTitle}

		for i, pr := range req.ClosedPRs {
			if usedPRs[i] {
				continue
			}

			for _, commit := range pr.ReceivedBySHAs {
				if commitIdx, ok := commitIDxBySHA[commit]; ok {
					usedCommits[commitIdx] = true
				}
			}

			category.PRs = append(category.PRs, pr)
		}

		for i, commit := range req.Commits {
			if usedCommits[i] {
				continue
			}

			category.Commits = append(category.Commits, commit)
		}

		if len(category.PRs) > 0 || len(category.Commits) > 0 {
			s.sortPRs(category.PRs)
			data.Categories = append(data.Categories, category)
		}
	}

	res, err := s.Evaluator.Evaluate(ctx, s.Template, data)
	if err != nil {
		return "", fmt.Errorf("executing template for changelog: %w", err)
	}

	return res, nil
}

func (s *Builder) assignPRs(
	prs []git.PullRequest,
	categories []categoryTmplData,
	commitIDxBySHA map[string]int,
	usedPRs []bool,
	usedCommits []bool,
) {
	priority := s.effectiveMatchPriority()
	markMatched := func(prIdx, catIdx int, pr git.PullRequest) {
		usedPRs[prIdx] = true
		categories[catIdx].PRs = append(categories[catIdx].PRs, pr)
		for _, commit := range pr.ReceivedBySHAs {
			if commitIdx, ok := commitIDxBySHA[commit]; ok {
				usedCommits[commitIdx] = true
			}
		}
	}

	for i, pr := range prs {
		if len(lo.Intersect(pr.Labels, s.IgnoreLabels)) > 0 {
			usedPRs[i] = true
			continue
		}

		if priority == MatchPriorityNone {
			for catIdx, category := range s.Categories {
				if matchBranch(category, pr) || matchLabels(category, pr) {
					markMatched(i, catIdx, pr)
				}
			}
			continue
		}

		if catIdx := s.matchCategoryWithPriority(pr, priority); catIdx >= 0 {
			markMatched(i, catIdx, pr)
		}
	}
}

func (s *Builder) matchCategoryWithPriority(pr git.PullRequest, priority MatchPriority) int {
	first, second := matchBranch, matchLabels
	if priority == MatchPriorityLabels {
		first, second = matchLabels, matchBranch
	}

	if idx := s.firstMatchingCategory(pr, first); idx >= 0 {
		return idx
	}
	return s.firstMatchingCategory(pr, second)
}

func (s *Builder) firstMatchingCategory(pr git.PullRequest, match func(CategoryConfig, git.PullRequest) bool) int {
	for i, category := range s.Categories {
		if match(category, pr) {
			return i
		}
	}
	return -1
}

func matchBranch(category CategoryConfig, pr git.PullRequest) bool {
	return category.BranchRe != nil && category.BranchRe.MatchString(pr.SourceBranch)
}

func matchLabels(category CategoryConfig, pr git.PullRequest) bool {
	return len(lo.Intersect(pr.Labels, category.Labels)) > 0
}

func (s *Builder) sortPRs(prs []git.PullRequest) {
	sort.Slice(prs, func(i, j int) bool {
		switch s.SortField {
		case "+number", "-number", "number":
			if strings.HasPrefix(s.SortField, "-") {
				return prs[i].Number > prs[j].Number
			}
			return prs[i].Number < prs[j].Number
		case "+author", "-author", "author":
			if strings.HasPrefix(s.SortField, "-") {
				if prs[i].Author == prs[j].Author {
					return prs[i].Number < prs[j].Number
				}
				return prs[i].Author.Username > prs[j].Author.Username
			}
			if prs[i].Author == prs[j].Author {
				return prs[i].Number < prs[j].Number
			}
			return prs[i].Author.Username < prs[j].Author.Username
		case "+title", "-title", "title":
			if strings.HasPrefix(s.SortField, "-") {
				return prs[i].Title > prs[j].Title
			}
			return prs[i].Title < prs[j].Title
		case "+closed", "-closed", "closed":
			if strings.HasPrefix(s.SortField, "-") {
				return prs[i].ClosedAt.After(prs[j].ClosedAt)
			}
			return prs[i].ClosedAt.Before(prs[j].ClosedAt)
		default:
			return prs[i].Number < prs[j].Number
		}
	})
}

type tmplData struct {
	From         string
	To           string
	Date         time.Time // always set to the time when the changelog is generated
	Extras       map[string]string
	Total        int // total number of PRs
	TotalCommits int // total number of commits
	Categories   []categoryTmplData
}

type categoryTmplData struct {
	Title   string
	PRs     []git.PullRequest
	Commits []git.Commit
}
