package handover

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"time"
)

const (
	saidReady   = "ready"
	saidServing = "serving"
	saidDeploy  = "deploy"
	saidLeaving = "leaving"
	saidFailed  = "failed"

	tellStart  = "start"
	tellLeave  = "leave"
	tellStay   = "stay"
	tellStop   = "stop"
	tellDeploy = "deploy"
)

type message struct {
	Type    string  `json:"type"`
	Version string  `json:"version,omitempty"`
	Error   string  `json:"error,omitempty"`
	Deploy  *Status `json:"deploy,omitempty"`

	StateUnreadable bool `json:"state_unreadable,omitempty"`
}

const (
	Preparing = "preparing"
	Waiting   = "waiting"
	Failed    = "failed"
)

type Status struct {
	State   string    `json:"state"`
	Version string    `json:"version,omitempty"`
	At      time.Time `json:"at"`
	Error   string    `json:"error,omitempty"`
}

func send(w io.Writer, m message) error {
	if err := json.NewEncoder(w).Encode(m); err != nil {
		return fmt.Errorf("write the message: %w", err)
	}
	return nil
}

func receive(r io.Reader, handle func(message)) {
	br := bufio.NewReader(r)
	for {
		line, err := br.ReadBytes('\n')
		var m message
		if json.Unmarshal(line, &m) == nil {
			handle(m)
		}
		if err != nil {
			return
		}
	}
}
