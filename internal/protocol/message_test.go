package protocol

import (
	"encoding/json"
	"testing"
)

func TestDecodeDataRejectsUnknownFields(t *testing.T) {
	message := Message{Type: TypeGameMove, Data: json.RawMessage(`{"direction":1,"unexpected":true}`)}
	_, err := DecodeData[struct {
		Direction int `json:"direction"`
	}](message)
	if err == nil {
		t.Fatal("unknown field should be rejected")
	}
}

func TestDecodeDataAcceptsValidPayload(t *testing.T) {
	message := Message{Type: TypeGameMove, Data: json.RawMessage(`{"direction":-1}`)}
	data, err := DecodeData[struct {
		Direction int `json:"direction"`
	}](message)
	if err != nil {
		t.Fatal(err)
	}
	if data.Direction != -1 {
		t.Fatalf("direction = %d, want -1", data.Direction)
	}
}
