package database

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

// sshServer is an SSH server that forwards connections and does nothing
// else: a bastion. It accepts one password and one public key.
type sshServer struct {
	addr     string
	host     ssh.Signer
	channels atomic.Int32 // forwarded connections opened
	logins   atomic.Int32
	mu       sync.Mutex
	conns    []net.Conn
}

func newSSHServer(t *testing.T, password string, key ssh.PublicKey) *sshServer {
	t.Helper()
	_, private, _ := ed25519.GenerateKey(rand.Reader)
	host, err := ssh.NewSignerFromKey(private)
	if err != nil {
		t.Fatal(err)
	}
	srv := &sshServer{host: host}
	config := &ssh.ServerConfig{
		PasswordCallback: func(c ssh.ConnMetadata, pw []byte) (*ssh.Permissions, error) {
			if c.User() == "ops" && string(pw) == password {
				return nil, nil
			}
			return nil, fmt.Errorf("wrong password")
		},
		PublicKeyCallback: func(c ssh.ConnMetadata, k ssh.PublicKey) (*ssh.Permissions, error) {
			if key != nil && c.User() == "ops" && string(k.Marshal()) == string(key.Marshal()) {
				return nil, nil
			}
			return nil, fmt.Errorf("unknown key")
		},
	}
	config.AddHostKey(host)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv.addr = listener.Addr().String()
	t.Cleanup(func() { listener.Close() })
	go func() {
		for {
			raw, err := listener.Accept()
			if err != nil {
				return
			}
			srv.mu.Lock()
			srv.conns = append(srv.conns, raw)
			srv.mu.Unlock()
			go func() {
				conn, chans, reqs, err := ssh.NewServerConn(raw, config)
				if err != nil {
					return
				}
				defer conn.Close()
				srv.logins.Add(1)
				go ssh.DiscardRequests(reqs)
				for ch := range chans {
					if ch.ChannelType() != "direct-tcpip" {
						ch.Reject(ssh.UnknownChannelType, "only forwarding")
						continue
					}
					var to struct {
						Host       string
						Port       uint32
						OriginHost string
						OriginPort uint32
					}
					if err := ssh.Unmarshal(ch.ExtraData(), &to); err != nil {
						ch.Reject(ssh.ConnectionFailed, "bad request")
						continue
					}
					target, err := net.Dial("tcp", net.JoinHostPort(to.Host, fmt.Sprint(to.Port)))
					if err != nil {
						ch.Reject(ssh.ConnectionFailed, err.Error())
						continue
					}
					channel, requests, err := ch.Accept()
					if err != nil {
						target.Close()
						continue
					}
					srv.channels.Add(1)
					go ssh.DiscardRequests(requests)
					go func() { io.Copy(channel, target); channel.Close() }()
					go func() { io.Copy(target, channel); target.Close() }()
				}
			}()
		}
	}()
	return srv
}

// knownHosts writes a known_hosts that knows the server, or one that
// knows nobody.
func (srv *sshServer) knownHosts(t *testing.T, known bool) string {
	t.Helper()
	file := filepath.Join(t.TempDir(), "known_hosts")
	line := ""
	if known {
		line = knownhosts.Line([]string{knownhosts.Normalize(srv.addr)}, srv.host.PublicKey()) + "\n"
	}
	if err := os.WriteFile(file, []byte(line), 0o600); err != nil {
		t.Fatal(err)
	}
	return file
}

func (srv *sshServer) ssh(t *testing.T) *SSH {
	host, port, _ := net.SplitHostPort(srv.addr)
	var p int
	fmt.Sscan(port, &p)
	return &SSH{Host: host, Port: p, User: "ops"}
}

// A real server, reached through a real SSH connection: every connection
// of the pool is a channel of it, and a tunnel that dropped is opened
// again.
func TestThroughAnSSHTunnel(t *testing.T) {
	for name, make := range map[string]func(*testing.T) target{"mysql": mysqlTarget, "postgres": postgresTarget} {
		t.Run(name, func(t *testing.T) {
			tg := make(t)
			public, private, _ := ed25519.GenerateKey(rand.Reader)
			signer, _ := ssh.NewSignerFromKey(private)
			_ = public
			srv := newSSHServer(t, "bastion-pw", signer.PublicKey())
			ctx := context.Background()
			s, _ := newStore(t)

			c := tg.conn
			c.SSH = srv.ssh(t)
			old := KnownHostsFile
			defer func() { KnownHostsFile = old }()

			// A bastion nobody vouched for is refused, with what to do.
			KnownHostsFile = srv.knownHosts(t, false)
			if _, err := s.ConnectWith(ctx, c, tg.password, "bastion-pw"); err == nil || !strings.Contains(err.Error(), "Connect to it once with ssh") {
				t.Fatalf("an unknown host: %v", err)
			}
			if srv.channels.Load() != 0 {
				t.Fatal("something went through before the host was checked")
			}
			KnownHostsFile = srv.knownHosts(t, true)
			if _, err := s.ConnectWith(ctx, c, tg.password, "wrong"); err == nil {
				t.Fatal("a wrong SSH password got through")
			}

			se, err := s.ConnectWith(ctx, c, tg.password, "bastion-pw")
			if err != nil {
				t.Fatal(err)
			}
			defer se.Close()
			if srv.channels.Load() == 0 {
				t.Fatal("the connection did not go through the tunnel")
			}
			if dbs, err := se.Databases(ctx); err != nil || !contains(dbs, tg.conn.Database) {
				t.Fatalf("%v %v", dbs, err)
			}

			// The bastion drops everybody; the next question reconnects.
			logins := srv.logins.Load()
			srv.mu.Lock()
			for _, raw := range srv.conns {
				raw.Close()
			}
			srv.mu.Unlock()
			se.Refresh()
			var again []string
			for try := 0; try < 3 && again == nil; try++ {
				again, err = se.Databases(ctx) // the pool's own retry may need a go
			}
			if err != nil || !contains(again, tg.conn.Database) {
				t.Fatalf("after the tunnel dropped: %v %v", again, err)
			}
			if srv.logins.Load() <= logins {
				t.Error("the tunnel was not opened again")
			}

			// A key in a file, with a passphrase kept as the secret.
			block, err := ssh.MarshalPrivateKeyWithPassphrase(private, "", []byte("key-phrase"))
			if err != nil {
				t.Fatal(err)
			}
			keyFile := filepath.Join(t.TempDir(), "id_ed25519")
			if err := os.WriteFile(keyFile, pem.EncodeToMemory(block), 0o600); err != nil {
				t.Fatal(err)
			}
			c.SSH.KeyFile = keyFile
			if _, err := s.ConnectWith(ctx, c, tg.password, ""); err == nil || !strings.Contains(err.Error(), "passphrase") {
				t.Errorf("a key with a passphrase and none given: %v", err)
			}
			keyed, err := s.ConnectWith(ctx, c, tg.password, "key-phrase")
			if err != nil {
				t.Fatal(err)
			}
			keyed.Close()
		})
	}
}

// The three TLS modes, against a server whose certificate is for other
// names than the one asked for.
func TestTLSModes(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer srv.Close()
	dir := t.TempDir()
	ca := filepath.Join(dir, "ca.pem")
	os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw}), 0o644)
	// Another authority: this package's test server always has the same
	// certificate, so one is made here.
	otherCA := filepath.Join(dir, "other.pem")
	os.WriteFile(otherCA, selfSigned(t), 0o644)

	handshake := func(tl *TLS) error {
		c := &Connection{Host: "db.internal", TLS: tl}
		cfg, err := tlsConfig(c, func(p string) string { return p })
		if err != nil {
			return err
		}
		conn, err := tls.Dial("tcp", srv.Listener.Addr().String(), cfg)
		if err != nil {
			return err
		}
		return conn.Close()
	}
	for name, tc := range map[string]struct {
		tls *TLS
		ok  bool
	}{
		"require checks nothing":                 {&TLS{Mode: TLSRequire}, true},
		"verify-ca with the authority":           {&TLS{Mode: TLSVerifyCA, CAFile: ca}, true},
		"verify-ca with another authority":       {&TLS{Mode: TLSVerifyCA, CAFile: otherCA}, false},
		"verify-ca with the system's":            {&TLS{Mode: TLSVerifyCA}, false},
		"verify-full with the wrong name":        {&TLS{Mode: TLSVerifyFull, CAFile: ca}, false},
		"verify-full with the certificate's":     {&TLS{Mode: TLSVerifyFull, CAFile: ca, ServerName: "example.com"}, true},
		"verify-full with another authority":     {&TLS{Mode: TLSVerifyFull, CAFile: otherCA, ServerName: "example.com"}, false},
		"a file that is not there":               {&TLS{Mode: TLSVerifyFull, CAFile: filepath.Join(dir, "none.pem")}, false},
		"a client certificate that is not there": {&TLS{Mode: TLSRequire, CertFile: "c.pem", KeyFile: "k.pem"}, false},
	} {
		if err := handshake(tc.tls); (err == nil) != tc.ok {
			t.Errorf("%s: %v", name, err)
		}
	}
	if cfg, err := tlsConfig(&Connection{Host: "h"}, nil); cfg != nil || err != nil {
		t.Errorf("no TLS asked for: %v %v", cfg, err)
	}
}

func selfSigned(t *testing.T) []byte {
	t.Helper()
	public, private, _ := ed25519.GenerateKey(rand.Reader)
	template := &x509.Certificate{SerialNumber: bigOne, IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	der, err := x509.CreateCertificate(rand.Reader, template, template, public, private)
	if err != nil {
		t.Fatal(err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
}

var bigOne = big.NewInt(1)

// TLS with a real server: MySQL makes itself a certificate nobody signed,
// so "require" gets through and checking it does not.
func TestTLSWithMySQL(t *testing.T) {
	tg := mysqlTarget(t)
	s, _ := newStore(t)
	ctx := context.Background()
	c := tg.conn
	c.TLS = &TLS{Mode: TLSRequire}
	se, err := s.ConnectWith(ctx, c, tg.password, "")
	if err != nil {
		t.Fatal(err)
	}
	defer se.Close()
	db, _ := se.pool("")
	var name, cipher string
	if err := db.QueryRowContext(ctx, "SHOW SESSION STATUS LIKE 'Ssl_cipher'").Scan(&name, &cipher); err != nil || cipher == "" {
		t.Errorf("the session is not encrypted: %q %v", cipher, err)
	}
	t.Log(cipher)
	c.TLS = &TLS{Mode: TLSVerifyFull}
	if _, err := s.ConnectWith(ctx, c, tg.password, ""); err == nil {
		t.Error("a certificate nobody signed passed the check")
	}
	plain, err := s.ConnectWith(ctx, tg.conn, tg.password, "")
	if err != nil {
		t.Fatal(err)
	}
	defer plain.Close()
	pdb, _ := plain.pool("")
	if err := pdb.QueryRowContext(ctx, "SHOW SESSION STATUS LIKE 'Ssl_cipher'").Scan(&name, &cipher); err != nil || cipher != "" {
		t.Errorf("with no TLS asked for: %q %v", cipher, err)
	}
}
