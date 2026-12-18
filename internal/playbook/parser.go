package playbook

import (
	"bytes"
	"fmt"

	"gopkg.in/yaml.v3"
)

func ParseYAML(data []byte) (*Playbook, error) {
	var pb Playbook
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)

	if err := dec.Decode(&pb); err != nil {
		return nil, fmt.Errorf("parse playbook yaml: %w", err)
	}
	return &pb, nil
}
