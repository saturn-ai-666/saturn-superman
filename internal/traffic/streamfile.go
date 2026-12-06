package traffic

import (
	"encoding/json"
	"io"
	"time"
)

type StreamBundle struct {
	Schema    string       `json:"schema"`
	CreatedAt time.Time    `json:"created_at"`
	Flows     []StreamFlow `json:"flows"`
}

func (s *StreamStore) ExportJSON(w io.Writer, device string, redact bool) error {
	flows := s.Flows(device)
	if redact {
		for i := range flows {
			flows[i].Note = RedactText(flows[i].Note)
			for j := range flows[i].Chunks {
				if len(flows[i].Chunks[j].Payload) > 0 && !flows[i].Chunks[j].Cut {
					flows[i].Chunks[j].Payload = []byte(RedactText(string(flows[i].Chunks[j].Payload)))
				}
			}
		}
	}
	bundle := StreamBundle{Schema: "superman.stream.v1", CreatedAt: time.Now(), Flows: flows}
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	return enc.Encode(bundle)
}

func DecodeStreamBundle(r io.Reader) (StreamBundle, error) {
	var bundle StreamBundle
	if err := json.NewDecoder(r).Decode(&bundle); err != nil {
		return StreamBundle{}, err
	}
	if bundle.Schema != "superman.stream.v1" {
		return StreamBundle{}, ErrFlowSchema
	}
	return bundle, nil
}

// ImportStreamBundle adds a decoded raw TCP/UDP archive to a live bounded
// stream store. IDs are regenerated for the same reason as HTTP flow imports.
func (s *StreamStore) ImportStreamBundle(bundle StreamBundle) []string {
	if s == nil {
		return nil
	}
	ids := make([]string, 0, len(bundle.Flows))
	for _, flow := range bundle.Flows {
		flow.ID = ""
		if id := s.Add(flow); id != "" {
			ids = append(ids, id)
		}
	}
	return ids
}
