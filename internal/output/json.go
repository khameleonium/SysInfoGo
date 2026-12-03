package output

import (
	"encoding/json"
)

type JSONFormatter struct {
	Indent bool
}

func NewJSONFormatter(indent bool) *JSONFormatter {
	return &JSONFormatter{Indent: indent}
}

func (f *JSONFormatter) Format(data *AggregatedData) string {
	var b []byte
	var err error
	if f.Indent {
		b, err = json.MarshalIndent(data, "", "  ")
	} else {
		b, err = json.Marshal(data)
	}
	if err != nil {
		errObj, _ := json.Marshal(map[string]string{"error": "failed to marshal json: " + err.Error()})
		return string(errObj) + "\n"
	}
	return string(b) + "\n"
}
