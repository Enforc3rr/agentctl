package aws

import (
	"context"
	"errors"
	"net"
	"strings"

	"github.com/aws/smithy-go"

	"github.com/Enforc3rr/agentctl/internal/module"
)

// friendly turns an SDK failure from an STS check into one short line with
// the fix. The full error stays in FriendlyError.Err (tui.log, --verbose).
// profileName may be empty (the default chain). No credential value is ever
// part of the short line.
func friendly(err error, profileName string) error {
	if err == nil {
		return nil
	}
	var fe *module.FriendlyError
	if errors.As(err, &fe) {
		return err
	}
	who := "the default credentials"
	login := "aws sso login"
	fix := "aws configure"
	if profileName != "" {
		who = "profile " + profileName
		login += " --profile " + profileName
		fix += " --profile " + profileName
	}
	low := strings.ToLower(err.Error())
	var api smithy.APIError
	code := ""
	if errors.As(err, &api) {
		code = api.ErrorCode()
	}
	var short string
	switch {
	case strings.Contains(low, "sso") && (strings.Contains(low, "expired") || strings.Contains(low, "token") || strings.Contains(low, "cache") || strings.Contains(low, "refresh")):
		short = "SSO session expired or never started: run " + login
	case code == "AccessDenied" || code == "AccessDeniedException" || code == "UnauthorizedOperation":
		short = "access denied for " + who + ": its role may not call sts or assume the role; check its permissions and trust policy"
	case code == "ExpiredToken" || code == "ExpiredTokenException" || code == "InvalidClientTokenId" || code == "SignatureDoesNotMatch" || code == "InvalidAccessKeyId":
		short = "AWS rejected the keys of " + who + ": check or rotate them (" + fix + ")"
	case isNetErr(err) || strings.Contains(low, "dial tcp") || strings.Contains(low, "no such host") || strings.Contains(low, "connection refused") || strings.Contains(low, "tls:"):
		short = "cannot reach AWS STS: check the network, proxy or modules.aws.endpoint"
	case strings.Contains(low, "failed to get shared config profile") || strings.Contains(low, "shared config profile"):
		short = "no such profile " + profileName + " in the AWS config: check the name in ~/.aws/config"
	case strings.Contains(low, "nocredentialproviders") || strings.Contains(low, "failed to retrieve credentials") || strings.Contains(low, "no ec2 imds") || strings.Contains(low, "static credentials are empty") || strings.Contains(low, "credential"):
		short = "no credentials for " + who + ": add keys or sign in (" + fix + ")"
	default:
		short = "AWS check failed for " + who + ": rerun with --verbose (CLI) or see tui.log for the full error"
	}
	return &module.FriendlyError{Short: short, Err: err}
}

func isNetErr(err error) bool {
	var ne net.Error
	return errors.Is(err, context.DeadlineExceeded) || errors.As(err, &ne)
}
