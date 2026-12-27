package http

import (
	"context"
	"crypto/rand"
	"errors"
	"net/http"
	"time"

	"github.com/pangolin-framework/pangolin/application"
	kcache "github.com/pangolin-framework/pangolin/kernel/cache"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/identity"
)

var ErrValidation = errors.New("VALIDATION_FAILED")
var ErrBodyTooLarge = errors.New("REQUEST_TOO_LARGE")

type PipelineOptions struct {
	Timeout      time.Duration
	MaxBodyBytes int64
	Manager      uow.UnitOfWorkManager
	ReadOnly     bool
	// Authenticate verifies the extracted bearer credential value. It keeps
	// the published Bearer-only profile; Credentials stays the default
	// extraction and no other scheme is consulted.
	Authenticate func(context.Context, string) (context.Context, error)
	// AuthenticateCredential verifies the full extracted credential. When it
	// is set, Credentials supplies pluggable request credential extraction
	// (nil defaults to Bearer). Exactly one authenticator must be configured.
	AuthenticateCredential func(context.Context, identity.Credential) (context.Context, error)
	// Credentials is the request credential extractor. nil means Bearer.
	Credentials    CredentialExtractor
	ResolveTenant  func(context.Context, *http.Request) (context.Context, error)
	ResolveScope   func(context.Context, *http.Request) (context.Context, error)
	Entry          func(context.Context) error
	Decode         func([]byte) (any, error)
	ResourcePolicy func(context.Context, any) error
	Work           func(context.Context, any) (any, error)
	// Rejected records a safe, independent security event. It cannot alter outcome.
	Rejected func(context.Context, error)
}
type Pipeline struct{ options PipelineOptions }

func notifyRejected(f func(context.Context, error), ctx context.Context, err error) {
	if f != nil {
		func() { defer func() { _ = recover() }(); f(context.WithoutCancel(ctx), err) }()
	}
}

func NewPipeline(o PipelineOptions) (*Pipeline, error) {
	if o.Timeout <= 0 || o.MaxBodyBytes <= 0 || isNilInterface(o.Manager) || (o.Authenticate == nil) == (o.AuthenticateCredential == nil) || o.ResolveTenant == nil || o.ResolveScope == nil || o.Entry == nil || o.Decode == nil || o.Work == nil {
		return nil, uow.ErrOptionsInvalid
	}
	return &Pipeline{o}, nil
}
func (p *Pipeline) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	o := p.options
	ctx, cancel := context.WithTimeout(r.Context(), o.Timeout)
	defer cancel()
	ctx = kcache.WithRequestMemo(ctx)
	r = r.Clone(ctx)
	r.Header.Set("X-Request-ID", rand.Text())
	fail := func(err error) {
		if o.Rejected != nil {
			func() { defer func() { _ = recover() }(); o.Rejected(context.WithoutCancel(r.Context()), err) }()
		}
		WriteError(w, r, err)
	}
	defer func() {
		if recover() != nil {
			fail(errors.New("INTERNAL"))
		}
	}()
	extract := o.Credentials
	if extract == nil {
		extract = BearerCredentials()
	}
	credential, present, extractErr := extract(r)
	if extractErr != nil {
		fail(extractErr)
		return
	}
	if !present || credential.Value == "" {
		fail(identity.ErrUnauthenticated)
		return
	}
	if o.AuthenticateCredential != nil {
		authenticated, err := o.AuthenticateCredential(ctx, credential)
		if err != nil {
			fail(err)
			return
		}
		ctx = authenticated
	} else {
		// The legacy token-string entry point is Bearer-only by contract: a
		// non-bearer credential must never be fed to it as a token value.
		if credential.Kind != identity.BearerKind {
			fail(identity.ErrUnauthenticated)
			return
		}
		authenticated, err := o.Authenticate(ctx, credential.Value)
		if err != nil {
			fail(err)
			return
		}
		ctx = authenticated
	}
	r = r.WithContext(ctx)
	ctx, err := o.ResolveTenant(ctx, r)
	if err != nil {
		fail(err)
		return
	}
	r = r.WithContext(ctx)
	ctx, err = o.ResolveScope(ctx, r)
	if err != nil {
		fail(err)
		return
	}
	r = r.WithContext(ctx)
	if err = o.Entry(ctx); err != nil {
		fail(err)
		return
	}
	raw, err := readBoundedBody(w, r, o.MaxBodyBytes)
	if err != nil {
		fail(err)
		return
	}
	dto, err := o.Decode(raw)
	if err != nil {
		fail(errors.Join(ErrValidation, err))
		return
	}
	work := func(c context.Context) (any, error) {
		if o.ResourcePolicy != nil {
			if err := o.ResourcePolicy(c, dto); err != nil {
				return nil, err
			}
		}
		return o.Work(c, dto)
	}
	if !o.ReadOnly {
		command(o.Manager, work, o.Rejected).ServeHTTP(w, r)
		return
	}
	if _, exists := o.Manager.Current(ctx); exists {
		fail(uow.ErrBusy)
		return
	}
	var result any
	err = application.Query(ctx, o.Manager, func(c context.Context) error { var e error; result, e = work(c); return e })
	if err != nil {
		fail(err)
		return
	}
	// Query result is encoded after its short read transaction completes.
	writeResult(w, r, result)
}
