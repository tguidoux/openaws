//go:build windows

package agent

import (
	"errors"

	"github.com/tguidoux/openaws/pkgs/v1/ssm/agentproto"
)

// startProcess is not implemented on Windows yet (no ConPTY support).
func startProcess(s agentproto.SessionPayload, shell string) (Process, error) {
	return nil, errors.New("interactive sessions are not supported on Windows by ssm-agent yet")
}
