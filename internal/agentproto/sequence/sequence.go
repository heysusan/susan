// Package sequence reads and writes the sequence number of a message of the run protocol, whatever its body. A recipient
// judges a message by it; nexus-collector replaces it by a number of its own when it relays the message.
package sequence

import (
	"google.golang.org/protobuf/reflect/protoreflect"

	agentv1 "github.com/gplanchat/susan/internal/agentproto/nexus/agent/v1"
)

// field returns the body of the message and its seq field, nil for a message without a body or whose body has no number.
func field(msg *agentv1.AgentMessage) (protoreflect.Message, protoreflect.FieldDescriptor) {
	m := msg.ProtoReflect()
	body := m.WhichOneof(m.Descriptor().Oneofs().ByName("body"))
	if body == nil {
		return nil, nil
	}
	inner := m.Get(body).Message()
	return inner, inner.Descriptor().Fields().ByName("seq")
}

// Of returns the sequence number of the message, 0 when it carries none.
func Of(msg *agentv1.AgentMessage) uint64 {
	body, seq := field(msg)
	if seq == nil {
		return 0
	}
	return body.Get(seq).Uint()
}

// Set gives the message the sequence number. It does nothing to a message that carries none.
func Set(msg *agentv1.AgentMessage, number uint64) {
	if body, seq := field(msg); seq != nil {
		body.Set(seq, protoreflect.ValueOfUint64(number))
	}
}
