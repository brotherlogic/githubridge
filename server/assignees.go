package server

import (
	"context"
	"log"

	"github.com/google/go-github/v74/github"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pb "github.com/brotherlogic/githubridge/proto"
)

func appendUnique(items []string, item string) []string {
	if item == "" {
		return items
	}
	for _, existing := range items {
		if existing == item {
			return items
		}
	}
	return append(items, item)
}

func extractAssignees(issue *github.Issue) []string {
	if issue == nil {
		return nil
	}
	var assignees []string
	for _, a := range issue.Assignees {
		assignees = appendUnique(assignees, a.GetLogin())
	}
	if len(assignees) == 0 && issue.Assignee != nil {
		assignees = appendUnique(assignees, issue.Assignee.GetLogin())
	}
	return assignees
}

// AddAssignee adds a GitHub user as an assignee on an issue.
func (s *Server) AddAssignee(ctx context.Context, req *pb.AddAssigneeRequest) (*pb.AddAssigneeResponse, error) {
	if req.GetAssignee() == "" {
		return nil, status.Errorf(codes.InvalidArgument, "you must set an assignee")
	}
	log.Printf("AddAssignee %v", req)

	issue, gr, err := s.client.Issues.AddAssignees(ctx, req.GetUser(), req.GetRepo(), int(req.GetId()), []string{req.GetAssignee()})
	if gr != nil {
		processResponse(gr, "issues-addassignees")
	}
	if err != nil {
		return nil, err
	}

	updated := extractAssignees(issue)
	s.issuesMu.Lock()
	for _, cached := range s.issues {
		if cached.GetRepo() == req.GetRepo() && cached.GetUser() == req.GetUser() && cached.GetId() == int64(req.GetId()) {
			if len(updated) > 0 {
				cached.Assignees = append([]string(nil), updated...)
			} else {
				cached.Assignees = appendUnique(cached.Assignees, req.GetAssignee())
			}
		}
	}
	s.issuesMu.Unlock()

	return &pb.AddAssigneeResponse{}, nil
}
