package sequence_test

import (
	"testing"

	agentv1 "github.com/gplanchat/susan/internal/agentproto/nexus/agent/v1"
	"github.com/gplanchat/susan/internal/agentproto/sequence"
)

func TestEveryNumberedBodyIsReadAndWritten(t *testing.T) {
	numbered := map[string]*agentv1.AgentMessage{
		"event":         {Body: &agentv1.AgentMessage_Event{Event: &agentv1.Event{Seq: 2}}},
		"result":        {Body: &agentv1.AgentMessage_Result{Result: &agentv1.Result{Seq: 2}}},
		"request":       {Body: &agentv1.AgentMessage_Request{Request: &agentv1.Request{Seq: 2}}},
		"usage report":  {Body: &agentv1.AgentMessage_UsageReport{UsageReport: &agentv1.UsageReport{Seq: 2}}},
		"state file":    {Body: &agentv1.AgentMessage_StateFile{StateFile: &agentv1.StateFile{Seq: 2}}},
		"plugin absent": {Body: &agentv1.AgentMessage_PluginAbsent{PluginAbsent: &agentv1.PluginAbsent{Seq: 2}}},
		"lost":          {Body: &agentv1.AgentMessage_Lost{Lost: &agentv1.Lost{Seq: 2, FirstSeq: 4, LastSeq: 5}}},
	}
	for name, msg := range numbered {
		if got := sequence.Of(msg); got != 2 {
			t.Errorf("%s: number %d, want 2", name, got)
		}
		sequence.Set(msg, 7)
		if got := sequence.Of(msg); got != 7 {
			t.Errorf("%s: number %d after Set, want 7", name, got)
		}
	}
	if lost := numbered["lost"].GetLost(); lost.GetFirstSeq() != 4 || lost.GetLastSeq() != 5 {
		t.Errorf("the range of a loss changed with its number: %v", lost)
	}
}

func TestAMessageWithoutANumberIsLeftAlone(t *testing.T) {
	for name, msg := range map[string]*agentv1.AgentMessage{
		"no body":   {},
		"heartbeat": {Body: &agentv1.AgentMessage_Heartbeat{Heartbeat: &agentv1.Heartbeat{}}},
		"hello":     {Body: &agentv1.AgentMessage_Hello{Hello: &agentv1.Hello{ResumeAfterSeq: 3}}},
	} {
		sequence.Set(msg, 7)
		if got := sequence.Of(msg); got != 0 {
			t.Errorf("%s: number %d, want none", name, got)
		}
	}
}
