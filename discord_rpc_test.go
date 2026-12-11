package main

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"testing"
)

func TestSetActivityWaitsForDiscordResponse(t *testing.T) {
	tests := []struct {
		name     string
		response string
		wantErr  string
	}{
		{
			name:     "accepted",
			response: `{"cmd":"SET_ACTIVITY","data":{},"nonce":"%s"}`,
		},
		{
			name:     "rejected",
			response: `{"cmd":"SET_ACTIVITY","evt":"ERROR","data":{"code":4000,"message":"invalid activity"},"nonce":"%s"}`,
			wantErr:  "Discord rejected SET_ACTIVITY (4000): invalid activity",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			client, server := net.Pipe()
			defer client.Close()
			defer server.Close()

			drpc := &DiscordRPC{conn: client}
			go drpc.readEvents()
			serverErr := make(chan error, 1)
			go func() {
				var header [8]byte
				if _, err := io.ReadFull(server, header[:]); err != nil {
					serverErr <- err
					return
				}
				length := binary.LittleEndian.Uint32(header[4:])
				payload := make([]byte, length)
				if _, err := io.ReadFull(server, payload); err != nil {
					serverErr <- err
					return
				}
				var command struct {
					Nonce string `json:"nonce"`
				}
				if err := json.Unmarshal(payload, &command); err != nil {
					serverErr <- err
					return
				}
				response := fmt.Appendf(nil, test.response, command.Nonce)
				frame := make([]byte, 8+len(response))
				binary.LittleEndian.PutUint32(frame[:4], 1)
				binary.LittleEndian.PutUint32(frame[4:8], uint32(len(response)))
				copy(frame[8:], response)
				_, err := server.Write(frame)
				serverErr <- err
			}()

			err := drpc.SetActivity(&Activity{Name: "Track"})
			if test.wantErr == "" {
				if err != nil {
					t.Fatalf("SetActivity() error = %v", err)
				}
			} else if err == nil || err.Error() != test.wantErr {
				t.Fatalf("SetActivity() error = %v, want %q", err, test.wantErr)
			}
			if err := <-serverErr; err != nil {
				t.Fatalf("mock Discord error = %v", err)
			}
		})
	}
}
