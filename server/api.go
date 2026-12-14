package server

import (
	"context"
	"fmt"
	"log"

	"github.com/google/go-github/v74/github"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	pb "github.com/brotherlogic/githubridge/proto"
)

var (
	creates = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "githubridge_creates",
		Help: "The number of repos being tracked",
	}, []string{"repo", "code"})

	serverRequests = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "githubridge_requests",
		Help: "The number of server requests",
	}, []string{"method", "status"})

	getRequests = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "githubridge_get_requests",
		Help: "The number of get requests",
	}, []string{"caller"})
)

func (s *Server) ServerInterceptor(ctx context.Context,
	req interface{},
	info *grpc.UnaryServerInfo,
	handler grpc.UnaryHandler) (interface{}, error) {
	h, err := handler(ctx, req)
	serverRequests.With(prometheus.Labels{"status": status.Convert(err).Code().String(), "method": info.FullMethod}).Inc()
	return h, err
}

func (s *Server) CreateIssue(ctx context.Context, req *pb.CreateIssueRequest) (*pb.CreateIssueResponse, error) {
	defer s.metrics()

	unlockCreate := s.lockCreateIssue(req.GetUser(), req.GetRepo(), req.GetTitle())
	defer unlockCreate()

	// Fail if an issue is open with that name
	s.issuesMu.RLock()
	log.Printf("Checking %v issues for dedup", len(s.issues))
	for _, issue := range s.issues {
		if issue.GetUser() == req.GetUser() &&
			issue.GetRepo() == req.GetRepo() &&
			issue.GetTitle() == req.GetTitle() &&
			issue.GetState() == pb.IssueState_ISSUE_STATE_OPEN {
			issueID := issue.GetId()
			log.Printf("Returning error with issue: %v", issue)
			s.issuesMu.RUnlock()
			return &pb.CreateIssueResponse{IssueId: issueID, AlreadyExistingIssue: true}, nil
		}
	}
	s.issuesMu.RUnlock()

	issueReq := &github.IssueRequest{
		Title: proto.String(req.GetTitle()),
		Body:  proto.String(req.GetBody()),
	}
	if len(req.GetAssignees()) > 0 {
		assignees := append([]string(nil), req.GetAssignees()...)
		issueReq.Assignees = &assignees
	}

	issue, resp, err := s.client.Issues.Create(ctx, req.GetUser(), req.GetRepo(), issueReq)
	processResponse(resp, "issues-create")
	if err != nil {
		creates.With(prometheus.Labels{"repo": req.GetRepo(), "code": fmt.Sprintf("%v", status.Code(err))}).Inc()
		return nil, err
	}

	creates.With(prometheus.Labels{"repo": req.GetRepo(), "code": fmt.Sprintf("%v", resp.StatusCode)}).Inc()
	if resp.StatusCode != 201 {
		return nil, fmt.Errorf("Bad response code: %v", resp.StatusCode)
	}

	assignees := extractAssignees(issue)
	if len(assignees) == 0 && len(req.GetAssignees()) > 0 {
		assignees = append([]string(nil), req.GetAssignees()...)
	}

	// Add this issue to the exisitng list
	s.issuesMu.Lock()
	s.issues = append(s.issues, &pb.GithubIssue{
		Repo:      req.GetRepo(),
		User:      req.GetUser(),
		Id:        int64(issue.GetNumber()),
		Title:     req.GetTitle(),
		State:     pb.IssueState_ISSUE_STATE_OPEN,
		Assignees: assignees,
	})
	s.issuesMu.Unlock()

	return &pb.CreateIssueResponse{IssueId: (int64(issue.GetNumber()))}, nil
}

func (s *Server) CloseIssue(ctx context.Context, req *pb.CloseIssueRequest) (*pb.CloseIssueResponse, error) {

	_, resp, err := s.client.Issues.Edit(ctx, req.GetUser(), req.GetRepo(), int(req.GetId()), &github.IssueRequest{
		State: proto.String("closed"),
	})
	processResponse(resp, "issues-edit")

	if err != nil {
		return nil, err
	}
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("Bad response code: %v", resp.StatusCode)
	}

	return &pb.CloseIssueResponse{}, nil
}

func (s *Server) GetIssue(ctx context.Context, req *pb.GetIssueRequest) (*pb.GetIssueResponse, error) {
	if req.GetCaller() == "" {
		return nil, status.Errorf(codes.InvalidArgument, "you must set a caller")
	}
	getRequests.With(prometheus.Labels{"caller": req.GetCaller()}).Inc()

	issue, resp, err := s.client.Issues.Get(ctx, req.GetUser(), req.GetRepo(), int(req.GetId()))
	processResponse(resp, "issues-get")

	if resp != nil && resp.StatusCode == 404 {
		return nil, status.Errorf(codes.NotFound, "Cannot find %v/%v/%v", req.User, req.GetRepo(), req.GetId())
	}

	if err != nil {
		return nil, err
	}

	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("Bad response code: %v", resp.StatusCode)
	}

	var labels []string
	for _, label := range issue.Labels {
		labels = append(labels, label.GetName())
	}

	subissues, resp, err := s.client.SubIssue.ListByIssue(ctx, req.GetUser(), req.GetRepo(), int64(req.GetId()), &github.IssueListOptions{})
	processResponse(resp, "subissues-listbyissue")

	var subs []*pb.GithubIssue
	for _, subissue := range subissues {
		resp, err := s.GetIssue(ctx, &pb.GetIssueRequest{
			User: *subissue.User.Name,
			Repo: *subissue.Repository.Name,
			Id:   int32(*subissue.ID),
		})
		if err != nil {
			return nil, err
		}

		subs = append(subs, &pb.GithubIssue{
			Id:        int64(*subissue.ID),
			User:      *subissue.User.Name,
			Repo:      *subissue.Repository.Name,
			State:     resp.GetState(),
			Labels:    resp.GetLabels(),
			SubIssues: resp.GetSubIssues(),
			Assignees: resp.GetAssignees(),
		})
	}

	return &pb.GetIssueResponse{
		State:     convertIssueState(issue.GetState()),
		Comments:  int32(issue.GetComments()),
		Labels:    labels,
		SubIssues: subs,
		Title:     issue.GetTitle(),
		Assignees: extractAssignees(issue),
	}, nil
}

func (s *Server) GetIssues(ctx context.Context, req *pb.GetIssuesRequest) (*pb.GetIssuesResponse, error) {
	s.issuesMu.RLock()
	issues := make([]*pb.GithubIssue, len(s.issues))
	for i, issue := range s.issues {
		if issue != nil {
			issues[i] = proto.Clone(issue).(*pb.GithubIssue)
		}
	}
	s.issuesMu.RUnlock()
	return &pb.GetIssuesResponse{Issues: issues}, nil
}
