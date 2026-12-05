package main

import (
	"crypto/rand"
	"strings"
	"time"

	"k8s.io/client-go/rest"

	"github.com/gplanchat/susan/internal/operator/domain"
)

type ctrlConfig = *rest.Config

// randomIDs makes run identifiers that a Kubernetes name accepts: "r" and 16 lowercase base32 characters.
type randomIDs struct{}

func (randomIDs) New() domain.RunID { return domain.RunID("r" + strings.ToLower(rand.Text()[:16])) }

func clockNow() time.Time { return time.Now() }
