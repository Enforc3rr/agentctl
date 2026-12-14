// Command fakecloud serves in-memory fakes of the GCP, GitHub and Kubernetes
// APIs for end-to-end tests of agentctl. Never use it for anything real.
// It must not import anything but internal/fakes.
//
//	fakecloud --gcp 127.0.0.1:9101 --github 127.0.0.1:9102 --github-key-out app.pem \
//	          --kube 127.0.0.1:9103 --kubeconfig-out kubeconfig
package main

import (
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"

	"github.com/Enforc3rr/agentctl/internal/fakes"
)

func main() {
	gcpAddr := flag.String("gcp", "", "listen address for the fake GCP APIs (IAM, CRM, IAM Credentials)")
	gcpToken := flag.String("gcp-token", "", "required bearer token for GCP (empty: any)")
	ghAddr := flag.String("github", "", "listen address for the fake GitHub API")
	ghKeyOut := flag.String("github-key-out", "", "write the fake App's private key (PEM) here")
	kubeAddr := flag.String("kube", "", "listen address for the fake Kubernetes API")
	kubeToken := flag.String("kube-token", "fake-admin-token", "admin bearer token for Kubernetes")
	kubeconfigOut := flag.String("kubeconfig-out", "", "write a kubeconfig for the fake cluster here")
	flag.Parse()
	if *gcpAddr == "" && *ghAddr == "" && *kubeAddr == "" {
		fmt.Fprintln(os.Stderr, "fakecloud: give at least one of --gcp, --github, --kube")
		os.Exit(2)
	}
	serve := func(name, addr string, h http.Handler) string {
		ln, err := net.Listen("tcp", addr)
		if err != nil {
			log.Fatalf("%s: %v", name, err)
		}
		url := "http://" + ln.Addr().String()
		go func() { log.Fatal(http.Serve(ln, logged(name, h))) }()
		return url
	}
	if *gcpAddr != "" {
		g := fakes.NewGCP()
		g.Token = *gcpToken
		fmt.Printf("gcp     %s   (iam_endpoint, crm_endpoint, iamcredentials_endpoint; any bearer token%s)\n", serve("gcp", *gcpAddr, g), map[bool]string{true: "", false: " = " + *gcpToken}[*gcpToken == ""])
	}
	if *ghAddr != "" {
		gh, err := fakes.NewGitHub()
		if err != nil {
			log.Fatal(err)
		}
		u := serve("github", *ghAddr, gh)
		if *ghKeyOut != "" {
			if err := os.WriteFile(*ghKeyOut, gh.KeyPEM(), 0o600); err != nil {
				log.Fatal(err)
			}
		}
		fmt.Printf("github  %s   (app_id %s, installation 1 on owner acme: repos api, web, infra; PAT ghp_fakebot = user bot)\n", u, gh.AppID)
	}
	if *kubeAddr != "" {
		k := fakes.NewKube(*kubeToken)
		u := serve("kube", *kubeAddr, k)
		if *kubeconfigOut != "" {
			if err := k.WriteKubeconfig(*kubeconfigOut, u); err != nil {
				log.Fatal(err)
			}
		}
		fmt.Printf("kube    %s   (admin token %s; ClusterRoles view, edit, admin)\n", u, *kubeToken)
	}
	fmt.Println("ready")
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	<-sig
}

func logged(name string, h http.Handler) http.Handler {
	quiet := os.Getenv("FAKECLOUD_QUIET") != ""
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !quiet {
			log.Printf("%s %s %s", name, r.Method, r.URL.RequestURI())
		}
		h.ServeHTTP(w, r)
	})
}
