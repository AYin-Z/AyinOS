package main

import (
	"encoding/json"
	"fmt"
	"os"
)

type Case struct {
	ID, Kind, Existing, Incoming, Target, Level, Expected string
	Versions                                              []string
	Bytes, Local, Independent                             bool
	Snapshot, Latest, Applied                             int
}

func classify(c Case) string {
	switch c.Kind {
	case "submission":
		if c.Existing == "" {
			return "created"
		}
		if c.Existing == c.Incoming {
			return "reused"
		}
		return "conflict"
	case "correction":
		for _, v := range c.Versions {
			if v == c.Target {
				return "appended"
			}
		}
		return "unknown_target"
	case "receipt":
		switch c.Level {
		case "reference_received":
			return c.Level
		case "bytes_verified":
			if c.Bytes {
				return c.Level
			}
		case "local_durable":
			if c.Bytes && c.Local {
				return c.Level
			}
		case "independent_replica_verified":
			if c.Bytes && c.Local && c.Independent {
				return c.Level
			}
		default:
			panic("unknown receipt level")
		}
		return "insufficient_evidence"
	case "watermark":
		if c.Applied >= c.Snapshot && c.Applied >= c.Latest {
			return "open"
		}
		return "blocked"
	default:
		panic("unknown case kind")
	}
}
func main() {
	data, err := os.ReadFile("tests/conformance/cases.json")
	if err != nil {
		panic(err)
	}
	var cases []Case
	if err = json.Unmarshal(data, &cases); err != nil {
		panic(err)
	}
	result := map[string]string{}
	for _, c := range cases {
		result[c.ID] = classify(c)
	}
	out, err := json.Marshal(result)
	if err != nil {
		panic(err)
	}
	fmt.Println(string(out))
}
