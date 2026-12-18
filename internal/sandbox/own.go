package sandbox

import "os"

// The sandboxed commands run as an unprivileged user, so files the
// service creates on their behalf must be handed over to it.

func chownPath(p string) error { return os.Chown(p, agentUID, agentUID) }

func chownFile(f *os.File) error { return f.Chown(agentUID, agentUID) }

func chownUnder(root *os.Root, rel string) error { return root.Chown(rel, agentUID, agentUID) }
