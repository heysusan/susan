package application

import (
	"context"
	"errors"

	"github.com/gplanchat/susan/internal/operator/domain"
)

// Verdict is the outcome of a dry run of a stack: refused as soon as one finding has the error severity.
type Verdict string

const (
	VerdictAccepted Verdict = "accepted"
	VerdictRefused  Verdict = "refused"
)

// StackReport is what a dry run of a stack gives: its verdict and every finding, warnings and errors alike.
type StackReport struct {
	Verdict  Verdict
	Warnings []domain.Warning
}

// FeatureRuntimeImage names the finding of a dry run on the image of the agent (runtime.image), which has no service.
const FeatureRuntimeImage domain.Feature = "runtime.image"

// CheckStack converts and checks a stack without creating a run: it stores nothing and takes no run ID. The stack needs no
// repository, and the store of stacks and the credentials are not required. An image of the agent that the registry does not
// hold, or that names another registry, is an error finding; a registry that does not answer is a *DependencyError.
func (o *Operator) CheckStack(ctx context.Context, project domain.ProjectID, stack domain.Stack) (StackReport, error) {
	known, err := o.d.Projects.Known(ctx, project)
	if err != nil {
		return StackReport{}, dep("projects", "known", err)
	}
	if !known {
		return StackReport{}, &UnknownProjectError{Project: project}
	}
	if o.d.Converter == nil {
		return StackReport{}, &StackUnsupportedError{}
	}
	if err := stack.ValidateFiles(); err != nil {
		return StackReport{}, err
	}
	env, err := o.d.Converter.Convert(ctx, stack)
	if err != nil {
		return StackReport{}, &StackConversionError{Err: err}
	}
	warnings := env.Warnings
	var outside *ImageOutsideRegistryError
	var missing *ImageMissingError
	switch err := o.checkImage(ctx, stack.Image); {
	case errors.As(err, &outside):
		warnings = append(warnings, imageFinding(stack.Image+" names another registry than the one of the cluster"))
	case errors.As(err, &missing):
		warnings = append(warnings, imageFinding(stack.Image+" is not found by the engine of the operator"))
	case err != nil:
		return StackReport{}, err
	}
	verdict := VerdictAccepted
	if (domain.Environment{Warnings: warnings}).Check() != nil {
		verdict = VerdictRefused
	}
	return StackReport{Verdict: verdict, Warnings: warnings}, nil
}

func imageFinding(reason string) domain.Warning {
	return domain.Warning{Severity: domain.ErrorSeverity, Feature: FeatureRuntimeImage, Reason: "image " + reason}
}
