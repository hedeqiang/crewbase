package tools

import "context"

// SSHService is the remote executor for a single selected conversation.
// The input carries an opaque binding, never a destination from the model.
const SSHKey = "workspace.ssh"

type SSHService interface {
	Target(agent, session, id string) (address, dir string, ok bool)
	Execute(context.Context, Call) (Result, error)
}

func SSHAllowed(name string) bool {
	switch name {
	case "read_file", "list_dir", "write_file", "edit_file", "bash":
		return true
	}
	return false
}
