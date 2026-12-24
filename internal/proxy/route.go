package proxy

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"maps"
	"net/http"
	"path"
	"slices"
	"strings"
	"sync"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"

	v1 "github.com/EugeneShtoka/kith/internal/api/backend/v1"
	"github.com/EugeneShtoka/kith/internal/api/backend/v1/backendv1connect"
	"github.com/EugeneShtoka/kith/internal/domain"
)

// methods is BackendService's methods.
var methods = v1.File_backend_v1_services_proto.Services().ByName("BackendService").Methods()

// sendHold is how long a Send whose bridge did not answer waits for its account's
// bridge, the same or the next, to send it with its txn (design-failover.md, step 5).
const sendHold = 5 * time.Second

// sendRetryEvery is how often a held Send is tried again within sendHold.
const sendRetryEvery = 250 * time.Millisecond

// route forwards a call to the bridge its account is served from: the account of the
// first ID in its request that names one, else the primary bridge.
func (p *proxy) route(w http.ResponseWriter, r *http.Request) {
	method := methods.ByName(protoreflect.Name(path.Base(r.URL.Path)))
	body, err := io.ReadAll(r.Body)
	if err != nil {
		http.Error(w, "kith-proxy: reading the request", http.StatusBadRequest)
		return
	}
	req := decodeRequest(method, r.Header, body)
	owner := ""
	if req != nil {
		owner = ownerIn(req.ProtoReflect())
	}
	if method != nil && method.Name() == "Send" {
		p.send(w, r, req, body, owner)
		return
	}
	r.Body = io.NopCloser(bytes.NewReader(body))
	r.ContentLength = int64(len(body))
	p.routes.bridges[p.routes.bridgeFor(owner)].forward.ServeHTTP(w, r)
}

// decodeRequest is the request body carries, in the Connect or gRPC encoding header
// names; nil for one it cannot read (compressed, another protocol).
func decodeRequest(method protoreflect.MethodDescriptor, header http.Header, body []byte) proto.Message {
	if method == nil {
		return nil
	}
	mt, err := protoregistry.GlobalTypes.FindMessageByName(method.Input().FullName())
	if err != nil {
		return nil
	}
	ctype, _, _ := strings.Cut(header.Get("Content-Type"), ";")
	codec, enveloped := strings.CutPrefix(ctype, "application/connect+")
	if !enveloped {
		codec, enveloped = strings.CutPrefix(ctype, "application/grpc+")
	}
	switch {
	case ctype == "application/grpc":
		codec, enveloped = "proto", true
	case !enveloped:
		if header.Get("Content-Encoding") != "" {
			return nil
		}
		codec, _ = strings.CutPrefix(ctype, "application/")
	}
	if enveloped {
		if len(body) < 5 || body[0] != 0 {
			return nil // compressed, or a frame flag only Connect's end carries
		}
		n := int64(binary.BigEndian.Uint32(body[1:5]))
		if int64(len(body)-5) < n {
			return nil
		}
		body = body[5 : 5+n]
	}
	m := mt.New().Interface()
	switch codec {
	case "proto":
		err = proto.Unmarshal(body, m)
	case "json":
		err = protojson.UnmarshalOptions{DiscardUnknown: true}.Unmarshal(body, m)
	default:
		return nil
	}
	if err != nil {
		return nil
	}
	return m
}

// encodeUnary is m in the unary encoding header names, as decodeRequest read it.
func encodeUnary(header http.Header, m proto.Message) ([]byte, bool) {
	ctype, _, _ := strings.Cut(header.Get("Content-Type"), ";")
	switch ctype {
	case "application/proto":
		b, err := proto.Marshal(m)
		return b, err == nil
	case "application/json":
		b, err := protojson.Marshal(m)
		return b, err == nil
	}
	return nil, false
}

// ownerIn is the owner of the account the first ID in m names, its fields read in
// their numbers' order and into each message they hold; "" when none does.
func ownerIn(m protoreflect.Message) string {
	fields := m.Descriptor().Fields()
	for i := range fields.Len() {
		fd := fields.Get(i)
		if !m.Has(fd) {
			continue
		}
		v := m.Get(fd)
		switch {
		case fd.IsList():
			l := v.List()
			for j := range l.Len() {
				if owner := ownerOfValue(fd, l.Get(j)); owner != "" {
					return owner
				}
			}
		case fd.IsMap():
			owner := ""
			v.Map().Range(func(k protoreflect.MapKey, mv protoreflect.Value) bool {
				if owner = ownerOf(k.String()); owner == "" {
					owner = ownerOfValue(fd.MapValue(), mv)
				}
				return owner == ""
			})
			if owner != "" {
				return owner
			}
		default:
			if owner := ownerOfValue(fd, v); owner != "" {
				return owner
			}
		}
	}
	return ""
}

func ownerOfValue(fd protoreflect.FieldDescriptor, v protoreflect.Value) string {
	switch fd.Kind() {
	case protoreflect.StringKind:
		return ownerOf(v.String())
	case protoreflect.MessageKind, protoreflect.GroupKind:
		return ownerIn(v.Message())
	}
	return ""
}

// send sends a Send at its account's bridge, minting its txn if it came without one.
// A bridge that does not answer has it held for sendHold and tried again, at whichever
// bridge the account is served from by then: the txn makes it one message
// (design-failover.md, step 4). An answer, an error among them, is the client's.
func (p *proxy) send(w http.ResponseWriter, r *http.Request, req proto.Message, body []byte, owner string) {
	if s, ok := req.(*v1.SendRequest); ok && s.GetDraft().GetTxnId() == "" {
		if s.GetDraft() == nil {
			s.Draft = &v1.Draft{}
		}
		s.Draft.TxnId = domain.NewTxnID()
		if b, ok := encodeUnary(r.Header, s); ok {
			body = b
		}
	}
	deadline := time.Now().Add(sendHold)
	for {
		b := p.routes.bridges[p.routes.bridgeFor(owner)]
		res, err := roundTrip(r, b, body)
		if err == nil {
			passOn(w, res)
			_ = res.Body.Close() // read to its end; nothing more to say of it
			return
		}
		if r.Context().Err() != nil || time.Now().After(deadline) {
			if werr := connect.NewErrorWriter().Write(w, r, b.up.Failure(err)); werr != nil {
				w.WriteHeader(http.StatusBadGateway)
			}
			return
		}
		sleep(r.Context(), sendRetryEvery)
	}
}

// passOn passes res to the client.
func passOn(w http.ResponseWriter, res *http.Response) {
	maps.Copy(w.Header(), res.Header)
	w.WriteHeader(res.StatusCode)
	_, _ = io.Copy(w, res.Body) // the client gone is all a failure here can be
}

// roundTrip sends r with body to bridge b.
func roundTrip(r *http.Request, b *bridge, body []byte) (*http.Response, error) {
	out := r.Clone(r.Context())
	out.RequestURI = ""
	out.URL.Scheme, out.URL.Host, out.Host = b.up.Scheme, "kithd", "kithd"
	out.Body = io.NopCloser(bytes.NewReader(body))
	out.ContentLength = int64(len(body))
	res, err := b.up.Client.Transport.RoundTrip(out)
	if err != nil {
		return nil, fmt.Errorf("kith-proxy: %w", err)
	}
	return res, nil
}

// merged answers the calls whose answers list accounts' rooms, messages and statuses,
// asked of every bridge some account is served from and merged; and the streams that
// say what changed, from each of those bridges.
type merged struct {
	backendv1connect.UnimplementedBackendServiceHandler
	routes *routes
}

// mergedMethods is the methods merged answers; the rest are routed.
var mergedMethods = []string{
	"Status", "Rooms", "Spaces", "Rail", "CachedUnread", "LastMessages", "LatestMessages", "CachedInvites", "Drafts",
	"Selves", "Accounts", "Identities", "Starred",
	"UnreadStream", "Invites", "Reactions", "NotificationStream", "Changed", "ActivityStream",
	"FollowStream", "Verifications",
}

// clientCall is one of a bridge client's unary methods.
type clientCall[Q, R any] func(backendv1connect.BackendServiceClient, context.Context, *connect.Request[Q]) (*connect.Response[R], error)

// askAll asks every bridge in use req through call, the primary first; the primary's
// failure is the answer, another's leaves its answer out.
func askAll[Q, R any](ctx context.Context, rt *routes, req *connect.Request[Q], call clientCall[Q, R]) (bridges []int, answers []*R, err error) {
	bridges = rt.inUse()
	answers = make([]*R, len(bridges))
	errs := make([]error, len(bridges))
	var wg sync.WaitGroup
	for i, b := range bridges {
		wg.Go(func() {
			res, err := call(rt.bridges[b].client, ctx, upstreamRequest(req))
			if err != nil {
				errs[i] = err
				return
			}
			answers[i] = res.Msg
		})
	}
	wg.Wait()
	if errs[0] != nil {
		return nil, nil, errs[0]
	}
	return bridges, answers, nil
}

// upstreamRequest is req as the proxy asks it of a bridge: its message and its profile.
func upstreamRequest[Q any](req *connect.Request[Q]) *connect.Request[Q] {
	out := connect.NewRequest(req.Msg)
	if p := req.Header().Get(profileHeader); p != "" {
		out.Header().Set(profileHeader, p)
	}
	return out
}

// mergeUnary is call's answers from every bridge in use, merged (mergeAnswers).
func mergeUnary[Q, R any, PR msg[R]](ctx context.Context, rt *routes, req *connect.Request[Q], call clientCall[Q, R]) (*connect.Response[R], error) {
	bridges, answers, err := askAll(ctx, rt, req, call)
	if err != nil {
		return nil, err
	}
	ms := make([]proto.Message, 0, len(answers))
	from := make([]int, 0, len(answers))
	for i, a := range answers {
		if a != nil {
			ms = append(ms, PR(a))
			from = append(from, bridges[i])
		}
	}
	return connect.NewResponse(mergeAnswers(rt, from, ms).(PR)), nil
}

// mergeAnswers is answers, the i-th from bridge from[i], the primary's first, as one:
// each list or map holds the entries whose account is served from the bridge that gave
// them (an entry naming no account: the primary's, and of a list of text, each one
// once); the rest is the primary's.
func mergeAnswers(rt *routes, from []int, answers []proto.Message) proto.Message {
	out := proto.Clone(answers[0])
	if len(answers) == 1 {
		return out
	}
	m := out.ProtoReflect()
	fields := m.Descriptor().Fields()
	for i := range fields.Len() {
		fd := fields.Get(i)
		switch {
		case fd.IsList():
			mergeList(rt, m, fd, from, answers)
		case fd.IsMap():
			mergeMap(rt, m, fd, from, answers)
		}
	}
	return out
}

// mergeList is mergeAnswers for the list fd of m.
func mergeList(rt *routes, m protoreflect.Message, fd protoreflect.FieldDescriptor, from []int, answers []proto.Message) {
	list := m.NewField(fd).List()
	var texts []string
	for j, a := range answers {
		src := a.ProtoReflect().Get(fd).List()
		for k := range src.Len() {
			v := src.Get(k)
			owner := ownerOfValue(fd, v)
			switch {
			case owner != "":
				if !rt.serves(owner, from[j]) {
					continue
				}
			case fd.Kind() == protoreflect.StringKind:
				if slices.Contains(texts, v.String()) {
					continue
				}
				texts = append(texts, v.String())
			case j != 0:
				continue
			}
			list.Append(v)
		}
	}
	setOrClear(m, fd, protoreflect.ValueOfList(list), list.Len())
}

// mergeMap is mergeAnswers for the map fd of m, its keys naming the accounts.
func mergeMap(rt *routes, m protoreflect.Message, fd protoreflect.FieldDescriptor, from []int, answers []proto.Message) {
	mp := m.NewField(fd).Map()
	for j, a := range answers {
		a.ProtoReflect().Get(fd).Map().Range(func(k protoreflect.MapKey, v protoreflect.Value) bool {
			owner := ownerOf(k.String())
			if owner == "" && j == 0 || owner != "" && rt.serves(owner, from[j]) {
				mp.Set(k, v)
			}
			return true
		})
	}
	setOrClear(m, fd, protoreflect.ValueOfMap(mp), mp.Len())
}

func setOrClear(m protoreflect.Message, fd protoreflect.FieldDescriptor, v protoreflect.Value, n int) {
	if n == 0 {
		m.Clear(fd)
		return
	}
	m.Set(fd, v)
}

// clientStream is one of a bridge client's server streams.
type clientStream[Q, R any] func(backendv1connect.BackendServiceClient, context.Context, *connect.Request[Q]) (*connect.ServerStreamForClient[R], error)

// fanIn is call's stream from every bridge in use, as one: a frame naming an account
// only from the bridge it is served from. It ends when any of them does, or an
// account moves, and the client opens it again.
func fanIn[Q, R any, PR msg[R]](ctx context.Context, rt *routes, req *connect.Request[Q], st *connect.ServerStream[R], call clientStream[Q, R]) error {
	turn := rt.now()
	bridges := rt.inUse()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var mu sync.Mutex
	done := false
	send := func(m *R) error {
		mu.Lock()
		defer mu.Unlock()
		if done {
			return context.Canceled
		}
		return st.Send(m)
	}
	defer func() { mu.Lock(); done = true; mu.Unlock() }()
	if err := send(nil); err != nil {
		return err
	}
	ended := make(chan error, len(bridges))
	for _, b := range bridges {
		go func() {
			s, err := call(rt.bridges[b].client, ctx, upstreamRequest(req))
			if err != nil {
				ended <- err
				return
			}
			defer func() { _ = s.Close() }()
			for s.Receive() {
				if owner := ownerIn(PR(s.Msg()).ProtoReflect()); owner != "" && !rt.serves(owner, b) {
					continue
				}
				if err := send(s.Msg()); err != nil {
					ended <- err
					return
				}
			}
			ended <- s.Err()
		}()
	}
	select {
	case err := <-ended:
		return err
	case <-turn:
		return nil
	case <-ctx.Done():
		return nil
	}
}

// Status is each account's status from the bridge it is served from, naming that
// bridge; the rest is the primary's.
func (h *merged) Status(ctx context.Context, req *connect.Request[v1.StatusRequest]) (*connect.Response[v1.StatusResponse], error) {
	bridges, answers, err := askAll(ctx, h.routes, req, backendv1connect.BackendServiceClient.Status)
	if err != nil {
		return nil, err
	}
	out := proto.Clone(answers[0]).(*v1.StatusResponse)
	out.Networks = nil
	for i, a := range answers {
		if a == nil {
			continue
		}
		b := bridges[i]
		for _, n := range a.GetNetworks() {
			owner, ok := h.routes.nameOf(b, accountName{n.GetNetwork(), n.GetAccount()})
			if ok && !h.routes.serves(owner, b) || !ok && i != 0 {
				continue
			}
			n = proto.Clone(n).(*v1.NetworkStatus)
			n.Bridge = h.routes.bridges[b].conf.Name
			out.Networks = append(out.Networks, n)
		}
	}
	return connect.NewResponse(out), nil
}

func (h *merged) Rooms(ctx context.Context, r *connect.Request[v1.RoomsRequest]) (*connect.Response[v1.RoomsResponse], error) {
	return mergeUnary[v1.RoomsRequest, v1.RoomsResponse](ctx, h.routes, r, backendv1connect.BackendServiceClient.Rooms)
}

func (h *merged) Spaces(ctx context.Context, r *connect.Request[v1.SpacesRequest]) (*connect.Response[v1.SpacesResponse], error) {
	return mergeUnary[v1.SpacesRequest, v1.SpacesResponse](ctx, h.routes, r, backendv1connect.BackendServiceClient.Spaces)
}

func (h *merged) Rail(ctx context.Context, r *connect.Request[v1.RailRequest]) (*connect.Response[v1.RailResponse], error) {
	return mergeUnary[v1.RailRequest, v1.RailResponse](ctx, h.routes, r, backendv1connect.BackendServiceClient.Rail)
}

func (h *merged) CachedUnread(ctx context.Context, r *connect.Request[v1.CachedUnreadRequest]) (*connect.Response[v1.CachedUnreadResponse], error) {
	return mergeUnary[v1.CachedUnreadRequest, v1.CachedUnreadResponse](ctx, h.routes, r, backendv1connect.BackendServiceClient.CachedUnread)
}

func (h *merged) LatestMessages(ctx context.Context, r *connect.Request[v1.LatestMessagesRequest]) (*connect.Response[v1.LatestMessagesResponse], error) {
	return mergeUnary[v1.LatestMessagesRequest, v1.LatestMessagesResponse](ctx, h.routes, r, backendv1connect.BackendServiceClient.LatestMessages)
}

func (h *merged) LastMessages(ctx context.Context, r *connect.Request[v1.LastMessagesRequest]) (*connect.Response[v1.LastMessagesResponse], error) {
	return mergeUnary[v1.LastMessagesRequest, v1.LastMessagesResponse](ctx, h.routes, r, backendv1connect.BackendServiceClient.LastMessages)
}

func (h *merged) CachedInvites(ctx context.Context, r *connect.Request[v1.CachedInvitesRequest]) (*connect.Response[v1.CachedInvitesResponse], error) {
	return mergeUnary[v1.CachedInvitesRequest, v1.CachedInvitesResponse](ctx, h.routes, r, backendv1connect.BackendServiceClient.CachedInvites)
}

func (h *merged) Drafts(ctx context.Context, r *connect.Request[v1.DraftsRequest]) (*connect.Response[v1.DraftsResponse], error) {
	return mergeUnary[v1.DraftsRequest, v1.DraftsResponse](ctx, h.routes, r, backendv1connect.BackendServiceClient.Drafts)
}

func (h *merged) Selves(ctx context.Context, r *connect.Request[v1.SelvesRequest]) (*connect.Response[v1.SelvesResponse], error) {
	return mergeUnary[v1.SelvesRequest, v1.SelvesResponse](ctx, h.routes, r, backendv1connect.BackendServiceClient.Selves)
}

func (h *merged) Starred(ctx context.Context, r *connect.Request[v1.StarredRequest]) (*connect.Response[v1.StarredResponse], error) {
	return mergeUnary[v1.StarredRequest, v1.StarredResponse](ctx, h.routes, r, backendv1connect.BackendServiceClient.Starred)
}

func (h *merged) Accounts(ctx context.Context, r *connect.Request[v1.AccountsRequest]) (*connect.Response[v1.AccountsResponse], error) {
	return mergeUnary[v1.AccountsRequest, v1.AccountsResponse](ctx, h.routes, r, backendv1connect.BackendServiceClient.Accounts)
}

func (h *merged) Identities(ctx context.Context, r *connect.Request[v1.IdentitiesRequest]) (*connect.Response[v1.IdentitiesResponse], error) {
	return mergeUnary[v1.IdentitiesRequest, v1.IdentitiesResponse](ctx, h.routes, r, backendv1connect.BackendServiceClient.Identities)
}

func (h *merged) UnreadStream(ctx context.Context, r *connect.Request[v1.UnreadStreamRequest], st *connect.ServerStream[v1.UnreadStreamResponse]) error {
	return fanIn(ctx, h.routes, r, st, backendv1connect.BackendServiceClient.UnreadStream)
}

func (h *merged) Invites(ctx context.Context, r *connect.Request[v1.InvitesRequest], st *connect.ServerStream[v1.InvitesResponse]) error {
	return fanIn(ctx, h.routes, r, st, backendv1connect.BackendServiceClient.Invites)
}

func (h *merged) Reactions(ctx context.Context, r *connect.Request[v1.ReactionsRequest], st *connect.ServerStream[v1.ReactionsResponse]) error {
	return fanIn(ctx, h.routes, r, st, backendv1connect.BackendServiceClient.Reactions)
}

func (h *merged) NotificationStream(ctx context.Context, r *connect.Request[v1.NotificationStreamRequest], st *connect.ServerStream[v1.NotificationStreamResponse]) error {
	return fanIn(ctx, h.routes, r, st, backendv1connect.BackendServiceClient.NotificationStream)
}

func (h *merged) Changed(ctx context.Context, r *connect.Request[v1.ChangedRequest], st *connect.ServerStream[v1.ChangedResponse]) error {
	return fanIn(ctx, h.routes, r, st, backendv1connect.BackendServiceClient.Changed)
}

func (h *merged) ActivityStream(ctx context.Context, r *connect.Request[v1.ActivityStreamRequest], st *connect.ServerStream[v1.ActivityStreamResponse]) error {
	return fanIn(ctx, h.routes, r, st, backendv1connect.BackendServiceClient.ActivityStream)
}

func (h *merged) FollowStream(ctx context.Context, r *connect.Request[v1.FollowStreamRequest], st *connect.ServerStream[v1.FollowStreamResponse]) error {
	return fanIn(ctx, h.routes, r, st, backendv1connect.BackendServiceClient.FollowStream)
}

func (h *merged) Verifications(ctx context.Context, r *connect.Request[v1.VerificationsRequest], st *connect.ServerStream[v1.VerificationsResponse]) error {
	return fanIn(ctx, h.routes, r, st, backendv1connect.BackendServiceClient.Verifications)
}
