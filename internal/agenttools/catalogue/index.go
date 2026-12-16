package catalogue

import (
	"bytes"
	"encoding/json"
	"fmt"

	"google.golang.org/protobuf/encoding/protojson"

	agenttoolsv1 "github.com/abrosimov/ergaleia/gen/ergaleia/agenttools/v1"
)

func buildIndex(tools []tool) *agenttoolsv1.Index {
	index := &agenttoolsv1.Index{}
	for _, t := range tools {
		index.Tools = append(index.Tools, &agenttoolsv1.IndexEntry{Path: t.path(), Manifest: t.manifest})
	}
	return index
}

// renderIndex re-indents protojson output because protojson deliberately varies its whitespace,
// and the up-to-date check compares bytes.
func renderIndex(index *agenttoolsv1.Index) ([]byte, error) {
	compact, err := protojson.MarshalOptions{UseProtoNames: true}.Marshal(index)
	if err != nil {
		return nil, fmt.Errorf("encoding index: %w", err)
	}
	var out bytes.Buffer
	if err := json.Indent(&out, compact, "", "  "); err != nil {
		return nil, fmt.Errorf("formatting index: %w", err)
	}
	out.WriteByte('\n')
	return out.Bytes(), nil
}
