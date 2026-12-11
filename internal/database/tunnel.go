package database

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"
	"golang.org/x/crypto/ssh/knownhosts"
)

// tunnel reaches a server through another machine, over SSH. Nothing
// listens on this machine for it: the drivers are given dial, and each
// connection of a pool is a channel of the one SSH connection.
//
// The other machine's key is checked against the user's known_hosts,
// like ssh does. A machine that is not there is refused, with how to add
// it: accepting a key nobody looked at is what the check is against.
type tunnel struct {
	config *ssh.ClientConfig
	addr   string

	mu     sync.Mutex
	client *ssh.Client
}

// newTunnel prepares one; nothing is connected until the first dial.
func newTunnel(s *SSH, secret, keyFile, knownHostsFile string, timeout time.Duration) (*tunnel, error) {
	var auth []ssh.AuthMethod
	switch {
	case keyFile != "":
		pem, err := os.ReadFile(keyFile)
		if err != nil {
			return nil, fmt.Errorf("database: the SSH key: %w", err)
		}
		signer, err := ssh.ParsePrivateKey(pem)
		var missing *ssh.PassphraseMissingError
		if errors.As(err, &missing) {
			if secret == "" {
				return nil, errors.New("database: the SSH key has a passphrase, and none is kept for this connection")
			}
			signer, err = ssh.ParsePrivateKeyWithPassphrase(pem, []byte(secret))
		}
		if err != nil {
			return nil, fmt.Errorf("database: the SSH key: %w", err)
		}
		auth = append(auth, ssh.PublicKeys(signer))
	case secret != "":
		auth = append(auth, ssh.Password(secret))
	default:
		sock := os.Getenv("SSH_AUTH_SOCK")
		if sock == "" {
			return nil, errors.New("database: the SSH tunnel has no key and no password, and no SSH agent is running")
		}
		auth = append(auth, ssh.PublicKeysCallback(func() ([]ssh.Signer, error) {
			conn, err := net.Dial("unix", sock)
			if err != nil {
				return nil, err
			}
			// The agent is asked once per handshake; the connection is
			// left to close with the process's other descriptors.
			return agent.NewClient(conn).Signers()
		}))
	}
	if knownHostsFile == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, err
		}
		knownHostsFile = filepath.Join(home, ".ssh", "known_hosts")
	}
	port := s.Port
	if port == 0 {
		port = 22
	}
	addr := net.JoinHostPort(s.Host, fmt.Sprint(port))
	check, err := knownhosts.New(knownHostsFile)
	if err != nil {
		return nil, fmt.Errorf("database: the SSH host %s cannot be checked: %w. Connect to it once with ssh, which records its key", addr, err)
	}
	return &tunnel{addr: addr, config: &ssh.ClientConfig{
		User: s.User, Auth: auth, Timeout: timeout,
		HostKeyCallback: func(hostname string, remote net.Addr, key ssh.PublicKey) error {
			err := check(hostname, remote, key)
			var ke *knownhosts.KeyError
			if errors.As(err, &ke) {
				if len(ke.Want) == 0 {
					return fmt.Errorf("the key of %s is not in %s. Connect to it once with ssh, which records it", hostname, knownHostsFile)
				}
				return fmt.Errorf("the key of %s is not the one in %s: it changed, or something is in between", hostname, knownHostsFile)
			}
			return err
		},
	}}, nil
}

func (t *tunnel) connect(ctx context.Context) (*ssh.Client, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.client != nil {
		return t.client, nil
	}
	d := net.Dialer{Timeout: t.config.Timeout}
	raw, err := d.DialContext(ctx, "tcp", t.addr)
	if err != nil {
		return nil, fmt.Errorf("database: the SSH tunnel: %w", err)
	}
	conn, chans, reqs, err := ssh.NewClientConn(raw, t.addr, t.config)
	if err != nil {
		raw.Close()
		return nil, fmt.Errorf("database: the SSH tunnel: %w", err)
	}
	t.client = ssh.NewClient(conn, chans, reqs)
	return t.client, nil
}

// dial opens a connection to addr as seen from the other machine. An SSH
// connection that died is opened again, once: a pool that reconnects
// after a night's sleep goes through here.
func (t *tunnel) dial(ctx context.Context, network, addr string) (net.Conn, error) {
	client, err := t.connect(ctx)
	if err != nil {
		return nil, err
	}
	conn, err := client.DialContext(ctx, network, addr)
	if err == nil {
		return conn, nil
	}
	var refused *ssh.OpenChannelError
	if errors.As(err, &refused) || ctx.Err() != nil {
		// The tunnel is fine; the server behind it is not there.
		return nil, fmt.Errorf("database: through the SSH tunnel: %w", err)
	}
	t.mu.Lock()
	if t.client == client {
		client.Close()
		t.client = nil
	}
	t.mu.Unlock()
	if client, err = t.connect(ctx); err != nil {
		return nil, err
	}
	conn, err = client.DialContext(ctx, network, addr)
	if err != nil {
		return nil, fmt.Errorf("database: through the SSH tunnel: %w", err)
	}
	return conn, nil
}

func (t *tunnel) close() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.client != nil {
		t.client.Close()
		t.client = nil
	}
}
