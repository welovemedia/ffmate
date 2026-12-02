package model

import "encoding/json"

type Label struct {
	ID    uint   `gorm:"primaryKey"`
	Value string `gorm:"uniqueIndex"`
}

// MarshalJSON encodes a label as its plain value (e.g. in backups), the id is database internal
func (l Label) MarshalJSON() ([]byte, error) {
	return json.Marshal(l.Value)
}

// UnmarshalJSON decodes a label from its plain value
func (l *Label) UnmarshalJSON(b []byte) error {
	return json.Unmarshal(b, &l.Value)
}
