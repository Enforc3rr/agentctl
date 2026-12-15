package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	sdk "github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/sts"
)

// motoEndpoint returns an AWS emulator: AGENTCTL_AWS_ENDPOINT, else a moto
// container started here (and removed again). It skips when neither exists.
func motoEndpoint(t *testing.T) string {
	t.Helper()
	if ep := os.Getenv("AGENTCTL_AWS_ENDPOINT"); ep != "" {
		return ep
	}
	if _, err := exec.LookPath("docker"); err != nil {
		t.Skip("no AGENTCTL_AWS_ENDPOINT and no docker for moto")
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close()
	out, err := exec.Command("docker", "run", "-d", "--rm", "-p", "127.0.0.1:"+itoa(port)+":5000", "-e", "MOTO_IAM_LOAD_MANAGED_POLICIES=true", "motoserver/moto").Output()
	if err != nil {
		t.Skipf("cannot start moto: %v", err)
	}
	cid := strings.TrimSpace(string(out))
	t.Cleanup(func() { _ = exec.Command("docker", "rm", "-f", cid).Run() })
	ep := "http://127.0.0.1:" + itoa(port)
	for i := 0; i < 150; i++ {
		if c, err := net.DialTimeout("tcp", "127.0.0.1:"+itoa(port), 100*time.Millisecond); err == nil {
			c.Close()
			time.Sleep(300 * time.Millisecond)
			return ep
		}
		time.Sleep(200 * time.Millisecond)
	}
	t.Skip("moto did not come up")
	return ""
}

func itoa(n int) string { b, _ := json.Marshal(n); return string(b) }

// callerARN asks the emulator who the credentials in file (profile) are.
func callerARN(t *testing.T, endpoint, file, profile string) (string, error) {
	t.Helper()
	cfg, err := awsconfig.LoadDefaultConfig(context.Background(),
		awsconfig.WithSharedCredentialsFiles([]string{file}), awsconfig.WithSharedConfigFiles([]string{}),
		awsconfig.WithSharedConfigProfile(profile), awsconfig.WithRegion("us-east-1"))
	if err != nil {
		return "", err
	}
	out, err := sts.NewFromConfig(cfg, func(o *sts.Options) { o.BaseEndpoint = sdk.String(endpoint) }).GetCallerIdentity(context.Background(), &sts.GetCallerIdentityInput{})
	if err != nil {
		return "", err
	}
	return sdk.ToString(out.Arn), nil
}

// TestRemoteCredentialsEndToEnd runs the real binary against moto: a remote
// machine with no workspace and no cloud keys fetches its agent's AWS
// credentials over the TLS control channel, uses them against moto, gets
// them refreshed by --watch (removed on SIGTERM), and loses access on revoke.
func TestRemoteCredentialsEndToEnd(t *testing.T) {
	if goruntime.GOOS == "windows" {
		t.Skip("uses a POSIX shell and signals")
	}
	aws := motoEndpoint(t)
	root, err := os.MkdirTemp("", "ac")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(root) })
	bin := filepath.Join(root, "agentctl")
	if out, err := exec.Command("go", "build", "-o", bin, "github.com/Enforc3rr/agentctl/cmd/agentctl").CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	listen := ln.Addr().String()
	ln.Close()

	const opKey, opSecret = "operatorkey", "operatorsecret-do-not-leak"
	opEnv := append(os.Environ(),
		"AGENTCTL_IDENTITY_FILE="+filepath.Join(root, "id.txt"),
		"AGENTCTL_CACHE_DIR="+filepath.Join(root, "cache"),
		"AGENTCTL_WORKSPACE="+filepath.Join(root, "w"),
		"AGENTCTL_NO_ANIMATION=1",
		"AWS_ACCESS_KEY_ID="+opKey, "AWS_SECRET_ACCESS_KEY="+opSecret, "AWS_REGION=us-east-1")
	home := filepath.Join(root, "home")
	_ = os.MkdirAll(home, 0o700)
	// The remote machine has no AWS keys of its own.
	remEnv := []string{"PATH=" + root + string(os.PathListSeparator) + os.Getenv("PATH"), "HOME=" + home, "XDG_CONFIG_HOME=" + filepath.Join(home, ".config")}
	runIn := func(env []string, args ...string) (string, string, error) {
		c := exec.Command(bin, args...)
		c.Env = env
		c.Dir = home
		var o, e bytes.Buffer
		c.Stdout, c.Stderr = &o, &e
		err := c.Run()
		return o.String(), e.String(), err
	}
	op := func(args ...string) string {
		t.Helper()
		o, e, err := runIn(opEnv, args...)
		if err != nil {
			t.Fatalf("%v: %v\n%s%s", args, err, o, e)
		}
		return o
	}
	op("init", filepath.Join(root, "w"))
	op("config", "set", "control.listen", listen)
	op("config", "set", "modules.aws.endpoint", aws)
	op("config", "set", "modules.aws.region", "us-east-1")
	op("role", "create", "s3-read", "-m", "aws", "--set", "managed_policies=[arn:aws:iam::aws:policy/AmazonS3ReadOnlyAccess]")
	op("agent", "create", "rem", "--runtime", "remote")
	op("bind", "rem", "s3-read", "--yes")

	ctx, cancel := context.WithCancel(context.Background())
	serve := exec.CommandContext(ctx, bin, "serve")
	serve.Env = opEnv
	serveErr := &syncBuf{}
	serve.Stderr = serveErr
	if err := serve.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cancel(); _ = serve.Wait() })
	for i := 0; i < 100; i++ {
		if c, err := net.DialTimeout("tcp", listen, 100*time.Millisecond); err == nil {
			c.Close()
			break
		}
		time.Sleep(50 * time.Millisecond)
	}

	fields := strings.Fields(op("agent", "enroll", "rem"))
	dir := filepath.Join(root, "remote-agent")
	jenv := append(append([]string{}, remEnv...), fields[0])
	if o, e, err := runIn(jenv, "join", fields[3], "--ca-sha256", fields[5], "--dir", dir); err != nil {
		t.Fatalf("join: %v\n%s%s", err, o, e)
	}
	agentEnv := append(append([]string{}, remEnv...), "AGENTCTL_CONTROL_URL=tls://"+listen,
		"AGENTCTL_CONTROL_CA="+filepath.Join(dir, "control-ca.pem"), "AGENTCTL_AGENT_TOKEN_FILE="+filepath.Join(dir, "control-token"))
	credDir := filepath.Join(dir, "credentials")
	awsFile := filepath.Join(credDir, "aws-credentials")

	// one shot: files 0600, env points at them, the credential works against moto
	o, e, err := runIn(agentEnv, "creds", "--write")
	if err != nil {
		t.Fatalf("creds --write: %v\n%s%s", err, o, e)
	}
	if fi, err := os.Stat(awsFile); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("aws-credentials: %v %v", fi, err)
	}
	if fi, _ := os.Stat(credDir); fi.Mode().Perm() != 0o700 {
		t.Fatalf("credentials folder mode %v", fi.Mode())
	}
	arn, err := callerARN(t, aws, awsFile, "s3-read")
	if err != nil || !strings.Contains(arn, "assumed-role/agentctl-rem--s3-read") {
		t.Fatalf("the remote agent's credential against moto: %q %v", arn, err)
	}
	body, _ := os.ReadFile(awsFile)
	if strings.Contains(string(body), opKey) || strings.Contains(string(body), opSecret) {
		t.Fatal("the operator's own key reached the remote machine")
	}
	envOut, _, err := runIn(agentEnv, "creds", "--module", "aws")
	if err != nil || !strings.Contains(envOut, "export AWS_SHARED_CREDENTIALS_FILE='"+awsFile+"'") || !strings.Contains(envOut, "export AWS_PROFILE='s3-read'") {
		t.Fatalf("env output: %v\n%s", err, envOut)
	}

	// credential_process, as an SDK would call it from ~/.aws/config (no environment loaded)
	cp, e, err := runIn(remEnv, "creds", "--format", "aws-credential-process", "--profile", "s3-read", "--agent-dir", dir)
	if err != nil {
		t.Fatalf("credential_process: %v\n%s", err, e)
	}
	var cpj struct {
		Version                                                int
		AccessKeyId, SecretAccessKey, SessionToken, Expiration string
	}
	if err := json.Unmarshal([]byte(cp), &cpj); err != nil || cpj.Version != 1 || cpj.AccessKeyId == "" || cpj.SessionToken == "" || cpj.Expiration == "" {
		t.Fatalf("credential_process output: %v %s", err, cp)
	}
	if _, err := os.Stat(filepath.Join(credDir, "aws-credentials")); err != nil {
		t.Fatal("credential_process removed files it does not own")
	}

	// the supervisor: writes, and removes everything when stopped
	_ = os.RemoveAll(credDir)
	watch := exec.Command(bin, "creds", "--watch")
	watch.Env = agentEnv
	watch.Dir = home
	werr := &syncBuf{}
	watch.Stderr = werr
	if err := watch.Start(); err != nil {
		t.Fatal(err)
	}
	pid := watch.Process
	done := make(chan error, 1)
	go func() { done <- watch.Wait() }()
	t.Cleanup(func() { _ = pid.Kill() })
	for i := 0; i < 100 && !fileExists(awsFile); i++ {
		time.Sleep(100 * time.Millisecond)
	}
	if !fileExists(awsFile) {
		t.Fatalf("--watch wrote nothing: %s", werr.String())
	}
	if err := pid.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("--watch exit on SIGTERM: %v %s", err, werr.String())
		}
	case <-time.After(10 * time.Second):
		t.Fatal("--watch did not stop")
	}
	if fileExists(awsFile) || fileExists(filepath.Join(credDir, "credentials.env")) {
		t.Fatal("credential files left after stop")
	}

	// revoke: nothing more is issued
	op("agent", "revoke", "rem")
	if o, e, err := runIn(agentEnv, "creds", "--write"); err == nil || !strings.Contains(o+e, "unauthorized") {
		t.Fatalf("creds after revoke: %v %s%s", err, o, e)
	}
	if fileExists(awsFile) {
		t.Fatal("a revoked agent got files")
	}

	audit := op("audit")
	if !strings.Contains(audit, "creds.issue") || !strings.Contains(audit, "aws/s3-read until ") {
		t.Errorf("audit lacks the issuance:\n%s", audit)
	}
	if strings.Contains(audit, opSecret) || strings.Contains(serveErr.String(), opSecret) {
		t.Error("the operator's secret is in the audit log or serve's output")
	}
	for _, line := range strings.Split(string(body), "\n") {
		if k, v, ok := strings.Cut(line, "="); ok && (strings.Contains(k, "secret") || strings.Contains(k, "token")) {
			if v = strings.TrimSpace(v); v != "" && (strings.Contains(audit, v) || strings.Contains(serveErr.String(), v) || strings.Contains(werr.String(), v)) {
				t.Errorf("%s value is in a log", strings.TrimSpace(k))
			}
		}
	}
}

func fileExists(p string) bool { _, err := os.Stat(p); return err == nil }
