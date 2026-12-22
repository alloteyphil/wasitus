package fingerprint

import "testing"

// TestOurHostsOutsideCompose covers deployments where our own services are
// not reached by their bare service name: Kubernetes DNS names, pod and VPC
// IPs, and hosts the operator lists in internal_hosts.
func TestOurHostsOutsideCompose(t *testing.T) {
	rs, err := LoadRules(nil, Options{InternalHosts: []string{
		"orders-service", "wallet-service", "storefront", "api", "github", ".corp.example",
	}})
	if err != nil {
		t.Fatal(err)
	}
	k8sSlow := `wallet did not answer: Post "http://wallet-service.payments.svc.cluster.local:8080/charge": context deadline exceeded`

	tests := []struct {
		name      string
		s         Sample
		wantClass Class
	}{
		{"k8s DNS name in a timeout message", Sample{Service: "orders-service", HTTPStatus: 504, Message: k8sSlow}, ClassCode},
		{"k8s DNS name as server address", Sample{Service: "orders-service", Outbound: true, ServerAddress: "wallet-service.payments.svc.cluster.local:8080", Message: "context deadline exceeded"}, ClassCode},
		{"pod IP refused", Sample{Service: "orders-service", Outbound: true, ServerAddress: "10.0.3.7:8080", Message: "dial tcp 10.0.3.7:8080: connect: connection refused"}, ClassCode},
		{"loopback", Sample{Service: "orders-service", Outbound: true, ServerAddress: "127.0.0.1:9000", HTTPStatus: 503}, ClassCode},
		{"operator domain", Sample{Service: "orders-service", Outbound: true, ServerAddress: "billing.corp.example", HTTPStatus: 503}, ClassCode},
		// Still third parties:
		{"public IP refused", Sample{Service: "wallet-service", Outbound: true, ServerAddress: "203.0.113.9:443", Message: "connect: connection refused"}, ClassDependency},
		{"provider name sharing no label", Sample{Service: "wallet-service", Outbound: true, ServerAddress: "api.mockpay.test", HTTPStatus: 503}, ClassDependency},
		{"our name as the first label of a public domain", Sample{Service: "wallet-service", Outbound: true, ServerAddress: "orders-service.evil.test", HTTPStatus: 503}, ClassDependency},
		{"a service called api does not own api.stripe.com", Sample{Service: "wallet-service", Outbound: true, ServerAddress: "api.stripe.com", HTTPStatus: 503}, ClassDependency},
		{"a service called github does not own github.com", Sample{Service: "wallet-service", Outbound: true, ServerAddress: "github.com", HTTPStatus: 503}, ClassDependency},
		{"a country domain", Sample{Service: "wallet-service", Outbound: true, ServerAddress: "api.io", HTTPStatus: 503}, ClassDependency},
		// Private names stay ours:
		{"k8s short name", Sample{Service: "orders-service", Outbound: true, ServerAddress: "wallet-service.payments", HTTPStatus: 503}, ClassCode},
		{"k8s namespace app", Sample{Service: "orders-service", Outbound: true, ServerAddress: "wallet-service.app:8080", Message: "connection refused"}, ClassCode},
		{"k8s namespace dev", Sample{Service: "orders-service", Outbound: true, ServerAddress: "wallet-service.dev", Message: "connection refused"}, ClassCode},
		{"k8s namespace test", Sample{Service: "orders-service", Outbound: true, ServerAddress: "wallet-service.test", Message: "connection refused"}, ClassCode},
		{"k8s namespace systems", Sample{Service: "orders-service", Outbound: true, ServerAddress: "wallet-service.systems", Message: "connection refused"}, ClassCode},
		{"k8s namespace of two letters", Sample{Service: "orders-service", Outbound: true, ServerAddress: "wallet-service.qa", Message: "connection refused"}, ClassCode},
		{"public name with our label", Sample{Service: "orders-service", Outbound: true, ServerAddress: "wallet-service.com", Message: "connection refused"}, ClassDependency},
		{"public name with our label, io", Sample{Service: "orders-service", Outbound: true, ServerAddress: "wallet-service.io", Message: "connection refused"}, ClassDependency},
		{"public name under a namespace-like ending", Sample{Service: "orders-service", Outbound: true, ServerAddress: "wallet-service.mockpay.dev", Message: "connection refused"}, ClassDependency},
		{"k8s name without the cluster domain", Sample{Service: "orders-service", Outbound: true, ServerAddress: "wallet-service.payments.svc", HTTPStatus: 503}, ClassCode},
		{"k8s name in a custom cluster domain", Sample{Service: "orders-service", Outbound: true, ServerAddress: "wallet-service.payments.svc.prod.example", HTTPStatus: 503}, ClassCode},
		{"private zone", Sample{Service: "orders-service", Outbound: true, ServerAddress: "api.prod.internal", HTTPStatus: 503}, ClassCode},
		// Punctuation after a URL is not part of the host:
		{"bracket after our host", Sample{Service: "orders-service", Message: "call failed (http://wallet-service): timed out"}, ClassCode},
		{"comma after our host", Sample{Service: "orders-service", Message: "GET http://wallet-service, timed out"}, ClassCode},
		{"semicolon after our host", Sample{Service: "orders-service", Message: "GET http://wallet-service; connection refused"}, ClassCode},
		{"bracket after a provider", Sample{Service: "orders-service", Message: "call failed (https://api.mockpay.test): timed out"}, ClassDependency},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got, rule := rs.Classify(tc.s); got != tc.wantClass {
				t.Errorf("Classify() = %s/%s, want %s", got, rule, tc.wantClass)
			}
		})
	}
}

// TestNarrowerBuiltins checks wording and statuses that used to be read as
// someone else's fault when they are usually ours.
func TestNarrowerBuiltins(t *testing.T) {
	rs := loadBuiltins(t)
	tests := []struct {
		name      string
		s         Sample
		wantClass Class
	}{
		{"coupon not yet valid is our code", Sample{Service: "orders-service", HTTPStatus: 400, Message: "coupon not yet valid"}, ClassCode},
		{"certificate not yet valid is expiry", Sample{Service: "wallet-service", Message: "x509: certificate is not yet valid"}, ClassExpiry},
		{"provider 400 is our bad request", Sample{Service: "wallet-service", Outbound: true, ServerAddress: "mockpay", HTTPStatus: 400}, ClassCode},
		{"provider 401 is our bad key", Sample{Service: "wallet-service", Outbound: true, ServerAddress: "mockpay", HTTPStatus: 401}, ClassCode},
		{"provider 422 is our bad payload", Sample{Service: "wallet-service", Outbound: true, ServerAddress: "mockpay", HTTPStatus: 422}, ClassCode},
		{"provider 500 is theirs", Sample{Service: "wallet-service", Outbound: true, ServerAddress: "mockpay", HTTPStatus: 500}, ClassDependency},
		{"provider call with no status is theirs", Sample{Service: "wallet-service", Outbound: true, ServerAddress: "mockpay"}, ClassDependency},
		{"provider 402 is still account", Sample{Service: "wallet-service", Outbound: true, ServerAddress: "mockpay", HTTPStatus: 402}, ClassAccount},
		{"provider 429 is still limit", Sample{Service: "wallet-service", Outbound: true, ServerAddress: "mockpay", HTTPStatus: 429}, ClassLimit},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got, rule := rs.Classify(tc.s); got != tc.wantClass {
				t.Errorf("Classify() = %s/%s, want %s", got, rule, tc.wantClass)
			}
		})
	}
}

// TestExceptionTypeCodes: a provider's code counts when only the exception
// type holds it, but our own frameworks' types of the same name do not.
func TestExceptionTypeCodes(t *testing.T) {
	rs := loadBuiltins(t)
	tests := []struct {
		exceptionType, message string
		want                   Class
	}{
		{"ExpiredTokenException", "The security token included in the request is expired", ClassExpiry},
		{"botocore.errorfactory.AccessDeniedException", "User is not authorized to perform: sqs:SendMessage", ClassAccount},
		{"AccessDeniedException", "User is not authorized", ClassAccount},
		{"ThrottlingException", "slow down", ClassLimit},
		{"software.amazon.awssdk.services.kms.model.LimitExceededException", "too many keys", ClassLimit},
		{"org.springframework.security.access.AccessDeniedException", "Access is denied", ClassCode},
		{"java.nio.file.AccessDeniedException", "/var/data", ClassCode},
		{"botocore.errorfactory.TooManyRequestsException", "slow down", ClassLimit},
		{"Aws::STS::Errors::ExpiredTokenException", "session", ClassExpiry},
		{"software.amazon.awssdk.services.sts.model.ExpiredTokenException", "session", ClassExpiry},
		{"com.acme.auth.ExpiredTokenException", "session ended", ClassCode},
		{"com.acme.TooManyRequestsException", "slow down", ClassCode},
		{"com.acme.ThrottlingException", "slow down", ClassCode},
		{"rest_framework.exceptions.Throttled", "slow down", ClassCode},
		{"org.apache.commons.fileupload.SizeLimitExceededException", "request too big", ClassCode},
	}
	for _, tt := range tests {
		s := Sample{Service: "orders-service", ExceptionType: tt.exceptionType, Message: tt.message}
		if got, rule := rs.Classify(s); got != tt.want {
			t.Errorf("%s: %s/%s, want %s", tt.exceptionType, got, rule, tt.want)
		}
	}
}

// TestPlainWordsNeedCorroboration: "token has expired" and "too many requests"
// are ours unless a provider was called, or other evidence agrees.
func TestPlainWordsNeedCorroboration(t *testing.T) {
	rs := loadBuiltins(t)
	session := Sample{Service: "auth-service", HTTPStatus: 401, Message: "token has expired"}
	limiter := Sample{Service: "storefront", Message: "too many requests from this client"}
	provider := func(msg string, status int) Sample {
		return Sample{Service: "wallet-service", Outbound: true, ServerAddress: "api.mockpay.test", HTTPStatus: status, Message: msg}
	}
	tests := []struct {
		name    string
		samples []Sample
		want    Class
	}{
		{"our users' sessions", []Sample{session, session}, ClassCode},
		{"our own rate limiter", []Sample{limiter, limiter}, ClassCode},
		{"a provider's token error", []Sample{provider("token has expired", 401)}, ClassExpiry},
		{"relayed next to the provider's own", []Sample{session, provider("token has expired", 401)}, ClassExpiry},
		{"rate limit next to the provider's 429", []Sample{limiter, provider("", 429)}, ClassLimit},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := rs.Group(tt.samples).Shares; got[tt.want] != 1 {
				t.Errorf("shares = %v, want all %s", got, tt.want)
			}
		})
	}
}

// TestOwnTokenErrorIsCode: our own auth refusing a user's expired token is not
// a provider's expiry, by its type or by its words.
func TestOwnTokenErrorIsCode(t *testing.T) {
	s := Sample{Service: "auth-service", HTTPStatus: 401, Message: "Token is expired",
		ExceptionType: "rest_framework_simplejwt.exceptions.ExpiredTokenError"}
	if got := loadBuiltins(t).Group([]Sample{s, s}).Shares; got[ClassCode] != 1 {
		t.Errorf("shares = %v, want all code", got)
	}
}
