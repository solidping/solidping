// Package sso serves the identity provider of an organization (spec
// 2026-12-31-01): the mail domains it proved it owns, its OpenID Connect
// connection, and the sign-in through it.
package sso

import (
	"context"
	"errors"
	"log/slog"
	"sync"

	"github.com/fclairamb/solidping/server/internal/config"
	"github.com/fclairamb/solidping/server/internal/db"
	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/idp"
	"github.com/fclairamb/solidping/server/internal/jobs/jobsvc"
)

// ErrOrganizationNotFound means that the organization of the path does not exist.
var ErrOrganizationNotFound = errors.New("organization not found")

// Options are the dependencies of the service.
type Options struct {
	DB     db.Service
	Jobs   jobsvc.Service
	Config *config.Config
	// Resolver looks the TXT records up.
	Resolver *idp.Resolver
}

// Service manages the identity provider of the organizations.
type Service struct {
	Options

	// locks serializes the changes of one organization.
	locks sync.Map
}

// NewService constructs a Service.
func NewService(opts *Options) *Service {
	return &Service{Options: *opts}
}

func (s *Service) lock(orgUID string) func() {
	value, _ := s.locks.LoadOrStore(orgUID, &sync.Mutex{})
	mutex, _ := value.(*sync.Mutex)
	mutex.Lock()

	return mutex.Unlock
}

func (s *Service) org(ctx context.Context, slug string) (*models.Organization, error) {
	org, err := s.DB.GetOrganizationBySlug(ctx, slug)
	if err != nil || org == nil {
		return nil, ErrOrganizationNotFound
	}

	return org, nil
}

func (s *Service) notifier() *idp.Notifier {
	return &idp.Notifier{DB: s.DB, Jobs: s.Jobs, BaseURL: s.Config.Server.BaseURL, Logger: slog.Default()}
}
