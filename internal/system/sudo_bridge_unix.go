//go:build !windows

package system

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"charm.land/log/v2"
	"github.com/freehold-digital/rwr/internal/reporting"
	"github.com/freehold-digital/rwr/internal/types"
)

const sudoAuthInvocation = "__rwr_sudo_auth"
const sudoAuthSocketEnv = "RWR_INTERNAL_SUDO_SOCKET"
const sudoAuthOK = "ok\n"

// The nested sudo wrapper re-enters this executable to ask the running RWR to
// authenticate. init also works when the executable is a test binary.
func init() {
	if len(os.Args) == 2 && os.Args[1] == sudoAuthInvocation {
		if err := sudoAuthClient(); err != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
}

func sudoAuthClient() error {
	endpoint := os.Getenv(sudoAuthSocketEnv)
	if endpoint == "" {
		return errors.New("missing sudo authentication endpoint")
	}
	conn, err := net.DialTimeout("unix", endpoint, 5*time.Second) // #nosec G704 -- Network is hardcoded to unix: local IPC cannot make an HTTP/network SSRF request.
	if err != nil {
		return err
	}
	defer closeBridgeResource(conn)
	// No deadline: the operator may take time, and the server closes the
	// connection when the command ends or the run is cancelled.
	answer, err := io.ReadAll(io.LimitReader(conn, 16))
	if err != nil {
		return err
	}
	if string(answer) != sudoAuthOK {
		return errors.New("sudo authentication was refused")
	}
	return nil
}

// sudoWrapper is the sudo that a captured child finds on PATH. When sudo's
// record has expired it asks RWR to show sudo -v in a popup, then runs the real
// sudo with -n, which can use the record but never prompt out of sight.
// Calls that manage authentication themselves pass straight through.
const sudoWrapper = `#!/bin/sh
# Copy the arguments, dropping -k: "sudo -k cmd" would ignore the record and
# prompt out of sight, so the wrapper resets the record and asks in the popup.
skip= opts=1 reset= direct= act= n=$#
for arg do
  if [ -n "$opts" ]; then
    if [ -n "$skip" ]; then
      skip=
    else
      case "$arg" in
        --) opts= ;;
        --validate|--list|--edit|--shell|--login) act=1 ;;
        --non-interactive|--stdin|--askpass|--remove-timestamp|--version|--help) direct=1 ;;
        --reset-timestamp) reset=1; continue ;;
        --user|--group|--prompt|--close-from|--chdir|--chroot|--host|--role|--type|--command-timeout|--other-user|--login-class|--auth-type) skip=1 ;;
        --*) ;;
        -?*)
          flags=${arg#-} kept=
          while [ -n "$flags" ]; do
            rest=${flags#?} flag=${flags%"${flags#?}"}
            case "$flag" in
              k) reset=1; flags=$rest; continue ;;
              [nSAKVh]) direct=1 ;;
              [vlesi]) act=1 ;;
              [ugpCDRTUrtac]) kept=$kept$flags; [ -n "$rest" ] || skip=1; break ;;
            esac
            kept=$kept$flag flags=$rest
          done
          [ -n "$kept" ] || continue
          arg=-$kept ;;
        [A-Za-z_]*=*) ;;
        *) opts= act=1 ;;
      esac
    fi
  else
    act=1
  fi
  set -- "$@" "$arg"
done
shift $n
if [ -n "$direct" ]; then
  [ -n "$reset" ] && set -- -k "$@"
  exec @sudo@ "$@"
fi
if [ -n "$reset" ]; then
  # Only resetting asks nothing, so it needs no popup.
  [ -z "$act" ] && exec @sudo@ -k "$@"
  @sudo@ -k </dev/null >/dev/null 2>&1
fi
@sudo@ -n -v </dev/null >/dev/null 2>&1 || @rwr@ ` + sudoAuthInvocation + ` </dev/null
exec @sudo@ -n "$@"
`

// installSudoBridge puts the wrapper on a captured child's PATH. The child
// stays in RWR's session, because sudo ties its record to the session. Its
// listener is closed before the private directory is removed.
//
// Elevated commands are sudo already, and a popup has its own terminal, so
// neither needs it.
func installSudoBridge(command *exec.Cmd, spec types.Command) (*sudoBridge, error) {
	if !mayPromptForSudo(spec) || spec.Elevated || spec.AsUser != "" || spec.Interactive || !reporting.SupportsInlinePrompts() {
		return nil, nil
	}
	sudoPath, err := exec.LookPath("sudo")
	if err != nil {
		if errors.Is(err, exec.ErrNotFound) && !sudoRequired(spec) {
			return nil, nil // optional nested sudo must not require sudo to be installed
		}
		return nil, err
	}
	executable, err := os.Executable()
	if err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp("", "rwr-sudo-")
	if err != nil {
		return nil, err
	}
	// Unix socket address limits are smaller than some user TMPDIR paths.
	if len(filepath.Join(dir, "socket")) > 100 {
		removeBridgeDirectory(dir)
		dir, err = os.MkdirTemp("/tmp", "rwr-sudo-")
		if err != nil {
			return nil, err
		}
	}
	quote := func(value string) string { return "'" + strings.ReplaceAll(value, "'", "'\\''") + "'" }
	wrapper := strings.NewReplacer("@sudo@", quote(sudoPath), "@rwr@", quote(executable)).Replace(sudoWrapper)
	// #nosec G306 -- Owner-only executable wrapper in a private 0700 directory; contains no secret.
	if err = os.WriteFile(filepath.Join(dir, "sudo"), []byte(wrapper), 0700); err != nil {
		removeBridgeDirectory(dir)
		return nil, err
	}
	// MkdirTemp creates the directory 0700, so only this user can connect. The
	// most a connection can do is make sudo ask the operator to authenticate.
	listener, err := net.Listen("unix", filepath.Join(dir, "socket"))
	if err != nil {
		removeBridgeDirectory(dir)
		return nil, err
	}
	ctx, cancel := context.WithCancel(RunContext())
	var handlers sync.WaitGroup
	acceptDone := make(chan struct{})
	go func() {
		defer close(acceptDone)
		for {
			conn, acceptErr := listener.Accept()
			if acceptErr != nil {
				return
			}
			handlers.Add(1)
			go func() {
				defer handlers.Done()
				defer closeBridgeResource(conn)
				// The wrapper just saw a cold record, so a warm answer
				// remembered from a minute ago is out of date.
				forgetSudoProbe()
				if authErr := ensureSudoCredentialsContext(ctx); authErr != nil {
					log.Debugf("nested sudo authentication: %v", authErr)
					return
				}
				if _, writeErr := io.WriteString(conn, sudoAuthOK); writeErr != nil {
					log.Debugf("answering nested sudo: %v", writeErr)
				}
			}()
		}
	}()
	var once sync.Once
	stop := func() {
		once.Do(func() {
			cancel()
			closeBridgeResource(listener)
			<-acceptDone
			handlers.Wait()
			// The command may have run sudo -k, so the next command checks again.
			forgetSudoProbe()
			removeBridgeDirectory(dir)
		})
	}
	command.Env = overrideEnvironment(command.Env, map[string]string{
		"PATH":            dir + string(os.PathListSeparator) + environmentValue(command.Env, "PATH"),
		sudoAuthSocketEnv: filepath.Join(dir, "socket"),
	})
	return &sudoBridge{stop: stop}, nil
}

func environmentValue(env []string, key string) string {
	for i := len(env) - 1; i >= 0; i-- {
		if value, ok := strings.CutPrefix(env[i], key+"="); ok {
			return value
		}
	}
	return ""
}

func overrideEnvironment(env []string, values map[string]string) []string {
	result := make([]string, 0, len(env)+len(values))
	for _, entry := range env {
		key, _, _ := strings.Cut(entry, "=")
		if _, replace := values[key]; !replace {
			result = append(result, entry)
		}
	}
	for key, value := range values {
		result = append(result, key+"="+value)
	}
	return result
}

func closeBridgeResource(resource io.Closer) {
	if err := resource.Close(); err != nil {
		log.Debugf("closing sudo bridge resource: %v", err)
	}
}

func removeBridgeDirectory(dir string) {
	if err := os.RemoveAll(dir); err != nil {
		log.Warnf("removing sudo bridge directory: %v", err)
	}
}
