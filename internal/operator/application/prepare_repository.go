package application

import (
	"context"
	"crypto/rand"
	"strings"
	"sync"

	"github.com/gplanchat/susan/internal/operator/domain"
)

// maxIDAttempts bounds the draws of an attributed id: with 36^8 ids, a second collision in a row already means the
// randomness is broken.
const maxIDAttempts = 8

// PreparedRepository is the preparation of the project of a repository. Repository is the full name the forge gives;
// Created tells a project recorded by this call from one found in the registry.
type PreparedRepository struct {
	Preparation *domain.Preparation
	Repository  string
	Created     bool
}

// PrepareRepository makes a repository of the forge of the cluster a project, or resumes the preparation of its project.
// The repository must exist on the forge; the project is looked up by repository in the registry, without regard to case.
// Without one, the operator attributes a new prj- id and records it with the repository, then runs the steps of Prepare,
// with the key of the model of the cluster. Two calls for one repository run one after the other: a token of the forge
// issued by one is never wiped by the other. A repository of an external forge, or one the forge does not hold, is an
// error and nothing is recorded.
func (p *Preparer) PrepareRepository(ctx context.Context, name string) (PreparedRepository, error) {
	repository, err := domain.ParseRepository(name)
	if err != nil {
		return PreparedRepository{}, err
	}
	if repository.External() {
		return PreparedRepository{}, &RepositoryExternalError{Repository: name}
	}
	unlock := p.locks.lock(strings.ToLower(name))
	defer unlock()

	full, found, err := p.Forge.Repository(ctx, name)
	if err != nil {
		return PreparedRepository{}, err
	}
	if !found {
		return PreparedRepository{}, &RepositoryUnknownError{Repository: name}
	}
	if full == "" {
		full = name
	}
	canonical, err := domain.ParseRepository(full)
	if err != nil {
		return PreparedRepository{}, err
	}
	project, created, err := p.projectOf(ctx, full)
	if err != nil {
		return PreparedRepository{}, err
	}
	if exists, marked, err := p.Cluster.Namespace(ctx, project); err != nil {
		return PreparedRepository{}, err
	} else if exists && !marked {
		return PreparedRepository{}, &ForeignNamespaceError{Namespace: string(project)}
	}
	recorded, _, err := p.Cluster.Repository(ctx, project)
	if err != nil {
		return PreparedRepository{}, err
	}
	if recorded != "" {
		// A project named by hand keeps the repository it records, in the case it records it.
		if canonical, err = domain.ParseRepository(recorded); err != nil {
			return PreparedRepository{}, err
		}
	}
	return PreparedRepository{Preparation: p.steps(ctx, project, canonical, map[string]string{}), Repository: canonical.String(), Created: created}, nil
}

// projectOf returns the project that records the repository, or records a new one under an attributed id. An id whose
// namespace exists, or that the registry holds for another repository, is drawn again.
func (p *Preparer) projectOf(ctx context.Context, repository string) (domain.ProjectID, bool, error) {
	project, found, err := p.Cluster.FindByRepository(ctx, repository)
	if err != nil || found {
		return project, false, err
	}
	random := p.Random
	if random == nil {
		random = rand.Reader
	}
	for range maxIDAttempts {
		id, err := domain.NewProjectID(random)
		if err != nil {
			return "", false, err
		}
		exists, _, err := p.Cluster.Namespace(ctx, id)
		if err != nil {
			return "", false, err
		}
		if exists {
			continue
		}
		recorded, err := p.Cluster.RecordRepository(ctx, id, repository)
		if err != nil {
			return "", false, err
		}
		if strings.EqualFold(recorded, repository) {
			return id, true, nil
		}
	}
	return "", false, &ProjectIDExhaustedError{Attempts: maxIDAttempts}
}

// repositoryLocks holds one lock per repository while a preparation of it runs; the zero value is ready, and a lock
// nobody holds nor waits for is dropped. The API of the operator runs on the elected leader only, so a lock of the process
// is a lock of the cluster.
type repositoryLocks struct {
	mu    sync.Mutex
	locks map[string]*repositoryLock
}

type repositoryLock struct {
	sync.Mutex
	users int
}

func (r *repositoryLocks) lock(key string) (unlock func()) {
	r.mu.Lock()
	if r.locks == nil {
		r.locks = map[string]*repositoryLock{}
	}
	l := r.locks[key]
	if l == nil {
		l = &repositoryLock{}
		r.locks[key] = l
	}
	l.users++
	r.mu.Unlock()
	l.Lock()
	return func() {
		l.Unlock()
		r.mu.Lock()
		defer r.mu.Unlock()
		if l.users--; l.users == 0 {
			delete(r.locks, key)
		}
	}
}
