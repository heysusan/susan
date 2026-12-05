package main

import "context"

// AskMessage is a question that the run asks you. The run then stops on its terminal state `waiting`.
type AskMessage struct {
	RunID       string   `json:"run_id"`
	QuestionID  string   `json:"question_id"`
	Kind        string   `json:"kind"`
	Question    string   `json:"question"`
	Options     []string `json:"options,omitempty"`
	Recommended string   `json:"recommended,omitempty"`
	ResumeStep  string   `json:"resume_step"`
}

// UsageMessage is the tokens of a step. The split between input and output is as AWF reports it, which is doubtful for
// some providers (finding 46), so the total is the figure to trust.
type UsageMessage struct {
	RunID        string `json:"run_id"`
	Step         string `json:"step"`
	Provider     string `json:"provider,omitempty"`
	Model        string `json:"model,omitempty"`
	TotalTokens  int    `json:"total_tokens"`
	InputTokens  int    `json:"input_tokens,omitempty"`
	OutputTokens int    `json:"output_tokens,omitempty"`
}

// Sender delivers the messages of the plugin to their recipient: nexus-collector in the pod, or nexus-operator.
type Sender interface {
	Send(ctx context.Context, m Message) error
	Ask(ctx context.Context, m AskMessage) error
	Report(ctx context.Context, m UsageMessage) error
}
