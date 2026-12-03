package provider

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"golang.org/x/crypto/ssh"

	"github.com/JerryBalmer1/terraform-provider-ansible/sdk/event"
)

// TestAccSSHTargetsE2E applies a config that runs one playbook over SSH against two sshd
// containers, from the container target, and reads the run back. Every piece is real: the target
// image is built here, both targets and their network are created here with the docker CLI, and
// the worker is a one-shot container of ANSIBLE_E2E_IMAGE joined to that network.
//
// It asserts, for both hosts: the run's per-host results (events.jsonl task results and recap, the
// data "ansible_run" attributes) and a marker file each target holds under its own name. Then it
// validates events.jsonl against schema/ and checks that no key material reached the artifacts.
//
// Opt-in: ANSIBLE_ACC_SSH=1. Needs Docker, network access (the ubuntu:24.04 base image and apt)
// and ANSIBLE_E2E_IMAGE, an EE image with an ssh client (Invoke-Build EEImage builds one). Every
// container, the network and the target image carry the label below; they are removed on exit and
// the test fails if any is left. A run that was killed before its cleanups ran leaves them behind,
// so the test first removes anything an earlier run left (removeSSHLeftovers).
func TestAccSSHTargetsE2E(t *testing.T) {
	if os.Getenv("ANSIBLE_ACC_SSH") == "" {
		t.Skip("set ANSIBLE_ACC_SSH=1 (and ANSIBLE_E2E_IMAGE) to run a playbook over SSH against two sshd containers")
	}
	eeImage := os.Getenv("ANSIBLE_E2E_IMAGE")
	if eeImage == "" {
		t.Fatal("ANSIBLE_ACC_SSH is set but ANSIBLE_E2E_IMAGE is not: set it to an EE image with an ssh client")
	}
	if _, err := exec.LookPath("docker"); err != nil {
		t.Fatalf("docker CLI not found: %v", err)
	}
	removeSSHLeftovers(t)

	suffix := randomSuffix(t)
	label := sshLabelKey + "=" + suffix
	targetImage := "tfpa-acc-ssh-target:" + suffix
	network := "tfpa-acc-ssh-" + suffix
	runID := sshRunIDPrefix + suffix
	hosts := []string{"node1", "node2"}
	containers := map[string]string{} // inventory host -> container name
	for _, h := range hosts {
		containers[h] = "tfpa-acc-ssh-" + h + "-" + suffix
	}

	// Registered first, so it runs last: nothing may be left once every cleanup has run.
	t.Cleanup(func() {
		var left []string
		for _, args := range [][]string{
			{"ps", "-a", "--filter", "label=" + label, "--format", "container {{.Names}}"},
			{"ps", "-a", "--filter", "label=" + exLabelRootRunID() + "=" + runID, "--format", "worker {{.Names}}"},
			{"network", "ls", "--filter", "label=" + label, "--format", "network {{.Name}}"},
			{"image", "ls", "--filter", "label=" + label, "--format", "image {{.Repository}}:{{.Tag}}"},
		} {
			out, err := exec.Command("docker", args...).Output()
			if err != nil {
				t.Errorf("docker %s: %v", strings.Join(args, " "), err)
			}
			left = append(left, strings.Fields(strings.ReplaceAll(strings.TrimSpace(string(out)), "\n", " \n"))...)
		}
		if len(left) > 0 {
			t.Errorf("left behind: %s", strings.Join(left, ", "))
		} else {
			t.Logf("cleanup proof: no container, worker, network or image labelled %s remains", label)
		}
	})
	t.Cleanup(func() { _ = exec.Command("docker", "image", "rm", "-f", targetImage).Run() })
	t.Cleanup(func() { _ = exec.Command("docker", "network", "rm", network).Run() })
	t.Cleanup(func() {
		for _, name := range containers {
			_ = exec.Command("docker", "rm", "-f", name).Run()
		}
	})

	privPEM, authorizedKey := newSSHKeyPair(t)

	docker(t, "build", "--label", label, "-t", targetImage, filepath.Join("testdata", "ssh_e2e", "target"))
	docker(t, "network", "create", "--label", label, network)
	for _, h := range hosts {
		docker(t, "run", "-d", "--label", label, "--name", containers[h], "--hostname", h,
			"--network", network, "-e", "AUTHORIZED_KEYS="+authorizedKey, targetImage)
	}
	for _, h := range hosts {
		waitForSSHD(t, containers[h])
	}

	content := t.TempDir()
	playbook, err := os.ReadFile(filepath.Join("testdata", "ssh_e2e", "playbook", "site.yml"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(content, "site.yml"), playbook, 0o644); err != nil {
		t.Fatal(err)
	}
	artifacts := t.TempDir()

	// The private key reaches only the write-only ssh_private_key, through an ephemeral variable.
	t.Setenv("TF_VAR_ssh_private_key", string(privPEM))

	var hostResources, hostRefs []string
	for _, h := range hosts {
		hostResources = append(hostResources, fmt.Sprintf(`
resource "ansible_host" %q {
  name = %q
  connection_options = {
    type = "ssh"
    host = %q
    user = "ansible"
  }
}
`, h, h, containers[h]))
		hostRefs = append(hostRefs, "ansible_host."+h)
	}
	config := `
variable "ssh_private_key" {
  type      = string
  sensitive = true
  ephemeral = true
}
` + strings.Join(hostResources, "") + fmt.Sprintf(`
resource "ansible_inventory" "lab" {
  name  = "ssh-e2e"
  hosts = [%s]
  variables = {
    ansible_python_interpreter = "/usr/bin/python3"
    ansible_ssh_common_args    = "-o StrictHostKeyChecking=no -o UserKnownHostsFile=/dev/null"
  }
}

data "ansible_run" "r" {
  run_id        = %q
  artifacts_dir = %q
}
`, strings.Join(hostRefs, ", "), runID, hclPath(artifacts)) + playbookRunConfig(fmt.Sprintf(`
    content         = %q
    playbook        = "site.yml"
    inventory       = ansible_inventory.lab.rendered
    run_id          = %q
    artifacts_dir   = %q
    timeouts        = { idle = "5m", job = "10m" }
    ssh_private_key = var.ssh_private_key
    target          = { container = { image = %q, network = %q } }
`, hclPath(content), runID, hclPath(artifacts), eeImage, network))

	runDir := filepath.Join(artifacts, runID)
	started := time.Now()
	resource.UnitTest(t, runTestCase(
		// The action runs on terraform_data.trigger's after_create.
		resource.TestStep{
			Config: config,
			Check: func(*terraform.State) error {
				if err := checkEventStream(filepath.Join(runDir, runEventStreamFile), runID); err != nil {
					return err
				}
				if err := checkSSHHostResults(filepath.Join(runDir, runEventStreamFile), hosts); err != nil {
					return err
				}
				for _, h := range hosts {
					out, err := exec.Command("docker", "exec", containers[h], "cat", "/tmp/tfpa-ssh-e2e-marker").CombinedOutput()
					if err != nil {
						return fmt.Errorf("marker on %s: %w: %s", h, err, out)
					}
					if got := strings.TrimSpace(string(out)); got != h {
						return fmt.Errorf("marker on %s (%s) = %q, want %q", h, containers[h], got, h)
					}
				}
				return checkNoKeyMaterial(runDir, string(privPEM))
			},
		},
		// The next plan reads the run back.
		resource.TestStep{
			Config: config,
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr("data.ansible_run.r", "found", "true"),
				resource.TestCheckResourceAttr("data.ansible_run.r", "status", "successful"),
				resource.TestCheckResourceAttr("data.ansible_run.r", "rc", "0"),
				resource.TestCheckResourceAttr("data.ansible_run.r", "changed_hosts.#", "2"),
				resource.TestCheckTypeSetElemAttr("data.ansible_run.r", "changed_hosts.*", "node1"),
				resource.TestCheckTypeSetElemAttr("data.ansible_run.r", "changed_hosts.*", "node2"),
				resource.TestCheckResourceAttr("data.ansible_run.r", "stats.node1.changed", "1"),
				resource.TestCheckResourceAttr("data.ansible_run.r", "stats.node2.changed", "1"),
				resource.TestCheckResourceAttr("data.ansible_run.r", "stats.node1.failures", "0"),
				resource.TestCheckResourceAttr("data.ansible_run.r", "stats.node2.failures", "0"),
				resource.TestCheckResourceAttr("data.ansible_run.r", "artifact_data", `{"answer":84}`), // set_stats sums 42 over both hosts
				func(*terraform.State) error { return checkNoKeyMaterial(runDir, string(privPEM)) },
			),
		},
	))
	t.Logf("apply, run and destroy took %s", time.Since(started).Round(time.Second))
}

// sshLabelKey is the label key every resource of this test carries; the value is the run's suffix.
const sshLabelKey = "tfpa-acc-ssh"

// sshRunIDPrefix starts the run_id of every run of this test, so its workers can be told apart.
const sshRunIDPrefix = "acc-ssh-"

// removeSSHLeftovers removes what an earlier, killed run of this test left on the engine, found by
// label: the sshd containers and the network and target image (label sshLabelKey, any value), and
// the worker containers whose tfansible.root_run_id starts with sshRunIDPrefix. Containers go first
// so the network and image are free. It assumes no other run of this test is in flight.
func removeSSHLeftovers(t *testing.T) {
	t.Helper()
	list := func(args ...string) []string {
		out, err := exec.Command("docker", args...).Output()
		if err != nil {
			t.Fatalf("docker %s: %v", strings.Join(args, " "), err)
		}
		return strings.Fields(string(out))
	}
	remove := func(kind string, args ...string) {
		if out, err := exec.Command("docker", args...).CombinedOutput(); err != nil {
			t.Fatalf("removing leftover %s (docker %s): %v\n%s", kind, strings.Join(args, " "), err, tail(out, 2000))
		}
		t.Logf("removed leftover %s %s", kind, args[len(args)-1])
	}

	for _, name := range list("ps", "-a", "--filter", "label="+sshLabelKey, "--format", "{{.Names}}") {
		remove("container", "rm", "-f", name)
	}
	// {{.ID}} then the root run id; a worker without the label prints only its ID.
	workers := list("ps", "-a", "--filter", "label="+exLabelWorker(), "--format", `{{.ID}} {{.Label "`+exLabelRootRunID()+`"}}`)
	for i := 0; i+1 < len(workers); i += 2 {
		if strings.HasPrefix(workers[i+1], sshRunIDPrefix) {
			remove("worker container", "rm", "-f", workers[i])
		}
	}
	for _, name := range list("network", "ls", "--filter", "label="+sshLabelKey, "--format", "{{.Name}}") {
		remove("network", "network", "rm", name)
	}
	seen := map[string]bool{}
	for _, id := range list("image", "ls", "--filter", "label="+sshLabelKey, "--format", "{{.ID}}") {
		if !seen[id] {
			seen[id] = true
			remove("image", "image", "rm", "-f", id)
		}
	}
}

// exLabelWorker is the label every container-target worker carries (internal/exec/container.Label,
// not imported here to keep this file's imports as they are).
func exLabelWorker() string { return "io.github.jerrybalmer1.terraform-provider-ansible.worker" }

// exLabelRootRunID is the label every worker container carries (internal/exec.LabelRootRunID; that
// package shares its name with os/exec, which this file uses).
func exLabelRootRunID() string { return "tfansible.root_run_id" }

func randomSuffix(t *testing.T) string {
	t.Helper()
	b := make([]byte, 4)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	return hex.EncodeToString(b)
}

// newSSHKeyPair returns a fresh ed25519 private key (OpenSSH PEM) and its authorized_keys line.
func newSSHKeyPair(t *testing.T) (privPEM []byte, authorizedKey string) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	blk, err := ssh.MarshalPrivateKey(priv, "tfpa-acc-ssh")
	if err != nil {
		t.Fatal(err)
	}
	sshPub, err := ssh.NewPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	return pem.EncodeToMemory(blk), strings.TrimSpace(string(ssh.MarshalAuthorizedKey(sshPub)))
}

func docker(t *testing.T, args ...string) {
	t.Helper()
	out, err := exec.Command("docker", args...).CombinedOutput()
	if err != nil {
		t.Fatalf("docker %s: %v\n%s", args[0], err, tail(out, 4000))
	}
}

// waitForSSHD waits until sshd in the container logs that it listens.
func waitForSSHD(t *testing.T, container string) {
	t.Helper()
	deadline := time.Now().Add(60 * time.Second)
	for {
		out, _ := exec.Command("docker", "logs", container).CombinedOutput()
		if bytes.Contains(out, []byte("Server listening")) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("sshd in %s did not start in 60s:\n%s", container, tail(out, 2000))
		}
		time.Sleep(500 * time.Millisecond)
	}
}

// checkSSHHostResults reads events.jsonl and requires, for every host: a task result with status
// ok on every task, a changed result on the marker task, and a clean recap on the run event.
func checkSSHHostResults(path string, hosts []string) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	type seen struct{ ok, changed int }
	perHost := map[string]*seen{}
	var recap map[string]event.HostStats
	for i, line := range bytes.Split(bytes.TrimSpace(b), []byte("\n")) {
		var e event.Envelope
		if err := json.Unmarshal(line, &e); err != nil {
			return fmt.Errorf("%s:%d: %w", path, i+1, err)
		}
		switch e.Kind {
		case event.KindTask:
			tp, err := e.Task()
			if err != nil {
				return err
			}
			for _, hr := range tp.Hosts {
				s := perHost[hr.Host]
				if s == nil {
					s = &seen{}
					perHost[hr.Host] = s
				}
				if hr.Status != event.StatusOK {
					return fmt.Errorf("task %q on %s: status %s (%s)", tp.Name, hr.Host, hr.Status, hr.Msg)
				}
				s.ok++
				if hr.Changed {
					s.changed++
				}
			}
		case event.KindRun:
			rp, err := e.Run()
			if err != nil {
				return err
			}
			if rp.Stats != nil {
				recap = rp.Stats
			}
		}
	}
	for _, h := range hosts {
		s := perHost[h]
		if s == nil {
			return fmt.Errorf("events.jsonl has no task result for host %s (saw %v)", h, perHost)
		}
		if s.ok < 5 || s.changed != 1 {
			return fmt.Errorf("host %s: %d ok task results, %d changed; want 5 ok (all tasks) and 1 changed", h, s.ok, s.changed)
		}
		st, found := recap[h]
		if !found {
			return fmt.Errorf("run recap has no entry for %s: %v", h, recap)
		}
		if st.Failed != 0 || st.Unreachable != 0 || st.Changed != 1 {
			return fmt.Errorf("run recap for %s: %+v", h, st)
		}
	}
	return nil
}

// checkNoKeyMaterial fails when any file under dir holds the private key: its PEM armor or its
// base64 body lines.
func checkNoKeyMaterial(dir, privPEM string) error {
	var needles []string
	for _, l := range strings.Split(strings.TrimSpace(privPEM), "\n") {
		if len(l) >= 16 {
			needles = append(needles, l)
		}
	}
	files := 0
	err := filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		files++
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		for _, n := range needles {
			if bytes.Contains(data, []byte(n)) {
				return fmt.Errorf("private key material left in %s", p)
			}
		}
		return nil
	})
	if err == nil && files == 0 {
		return fmt.Errorf("no artifacts under %s", dir)
	}
	return err
}
