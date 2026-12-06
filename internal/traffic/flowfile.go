package traffic

import (
	"encoding/json"
	"io"
	"time"
)

// FlowBundle is Superman's versioned, JSON flow interchange format. It keeps
// the same one-flow shape for HTTP/1, HTTP/2, HTTP/3 and WebSocket traffic so
// replay and plugins do not need protocol-specific files.
type FlowBundle struct {
	Schema    string         `json:"schema"`
	CreatedAt time.Time      `json:"created_at"`
	Flows     []ExportedFlow `json:"flows"`
}

type ExportedFlow struct {
	Request Request `json:"request"`
	Bodies  Bodies  `json:"bodies"`
}

// ExportJSON writes a bounded snapshot of the store. The caller chooses
// whether bodies are included and whether credentials are redacted. Raw
// export is intended for the local owner only; agent-facing APIs continue to
// use the redacted gateway path.
func (s *Store) ExportJSON(w io.Writer, q Query, bodies, redact bool) error {
	flows := s.Requests(q)
	bundle := FlowBundle{Schema: "superman.flow.v1", CreatedAt: time.Now(), Flows: make([]ExportedFlow, 0, len(flows))}
	for _, request := range flows {
		flow := ExportedFlow{Request: request}
		if bodies {
			if captured, err := s.Bodies(request.Device, request.ID, BodyMax); err == nil {
				flow.Bodies = captured
			}
		}
		if redact {
			redactExport(&flow)
		}
		bundle.Flows = append(bundle.Flows, flow)
	}
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	return enc.Encode(bundle)
}

// DecodeFlowBundle reads a Superman flow bundle without adding it to a live
// store. Callers can use the result for replay, comparison, or import into a
// test report.
func DecodeFlowBundle(r io.Reader) (FlowBundle, error) {
	var bundle FlowBundle
	if err := json.NewDecoder(r).Decode(&bundle); err != nil {
		return FlowBundle{}, err
	}
	if bundle.Schema != "superman.flow.v1" {
		return FlowBundle{}, ErrFlowSchema
	}
	return bundle, nil
}

// ImportFlowBundle adds a decoded bundle to a live bounded store and returns
// the newly assigned request ids. Imported ids are regenerated so a replayed
// archive cannot collide with currently retained live traffic.
func (s *Store) ImportFlowBundle(bundle FlowBundle) []string {
	if s == nil {
		return nil
	}
	ids := make([]string, 0, len(bundle.Flows))
	for _, flow := range bundle.Flows {
		flow.Request.ID = ""
		if id := s.Add(flow.Request, flow.Bodies); id != "" {
			ids = append(ids, id)
		}
	}
	return ids
}

var ErrFlowSchema = flowSchemaError{}

type flowSchemaError struct{}

func (flowSchemaError) Error() string { return "traffic: unsupported flow schema" }

func redactExport(flow *ExportedFlow) {
	flow.Request.URL = RedactURL(flow.Request.URL)
	flow.Request.Note = RedactText(flow.Request.Note)
	flow.Request.Headers = RedactHeaders(flow.Request.Headers)
	flow.Request.ResponseHeaders = RedactHeaders(flow.Request.ResponseHeaders)
	flow.Request.RequestTrailers = RedactHeaders(flow.Request.RequestTrailers)
	flow.Request.ResponseTrailers = RedactHeaders(flow.Request.ResponseTrailers)
	for i, message := range flow.Request.Messages {
		if message.Opcode != 2 {
			flow.Request.Messages[i].Payload = []byte(RedactText(string(message.Payload)))
		}
	}
	for i, frame := range flow.Request.Frames {
		if frame.Opcode != 2 {
			flow.Request.Frames[i].Payload = []byte(RedactText(string(frame.Payload)))
		}
	}
	if flow.Bodies.RequestType != "" {
		if text, binary := RedactBody(flow.Bodies.RequestType, flow.Bodies.Request); !binary {
			flow.Bodies.Request = []byte(text)
		}
	}
	if flow.Bodies.ResponseType != "" {
		if text, binary := RedactBody(flow.Bodies.ResponseType, flow.Bodies.Response); !binary {
			flow.Bodies.Response = []byte(text)
		}
	}
}
