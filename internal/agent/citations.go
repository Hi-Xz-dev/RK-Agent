package agent

import (
	"encoding/json"
	"strconv"
	"strings"
)

type citationIDs []int

func (ids *citationIDs) UnmarshalJSON(data []byte) error {
	var values []json.RawMessage
	if err := json.Unmarshal(data, &values); err != nil {
		return err
	}
	*ids = nil
	for _, value := range values {
		// Some local models emit citation numbers as strings.
		raw := strings.Trim(string(value), "\"")
		if id, err := strconv.Atoi(raw); err == nil && id > 0 {
			*ids = append(*ids, id)
		}
	}
	return nil
}
