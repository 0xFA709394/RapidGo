package grpcx

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/dynamicpb"

	"github.com/rapidgo/rapidgo/errorsx"
	"github.com/rapidgo/rapidgo/httpx"
)

// Gateway 将 HTTP/JSON 请求映射到 gRPC unary 方法，使用 protojson 编解码
// 请求与响应。路由需要显式注册（而不是依赖 proto google.api.http 注解）。
type Gateway struct {
	conn     *grpc.ClientConn
	forward  []string
	envelope bool
	maxBody  int64

	routes     []gatewayRoute
	registered bool
}

type gatewayRoute struct {
	method   string
	path     string
	params   []string
	fullPath string
	desc     protoreflect.MethodDescriptor
}

// GatewayOption 配置 Gateway。
type GatewayOption func(*Gateway)

// WithGatewayForwardHeaders 设置转发到 gRPC metadata 的 HTTP Header。
func WithGatewayForwardHeaders(headers ...string) GatewayOption {
	return func(g *Gateway) {
		g.forward = append([]string(nil), headers...)
	}
}

// WithGatewayEnvelope 控制是否用统一响应包裹 protojson（{"code":0,"msg":"ok","data":...}）。
func WithGatewayEnvelope(enabled bool) GatewayOption {
	return func(g *Gateway) { g.envelope = enabled }
}

// WithGatewayMaxBodyBytes 设置请求体上限，默认 4 MiB。
func WithGatewayMaxBodyBytes(limit int64) GatewayOption {
	return func(g *Gateway) {
		if limit > 0 {
			g.maxBody = limit
		}
	}
}

// NewGateway 创建 HTTP 到 gRPC 的桥接器。
func NewGateway(conn *grpc.ClientConn, opts ...GatewayOption) (*Gateway, error) {
	if conn == nil {
		return nil, errors.New("grpcx: gateway connection required")
	}
	g := &Gateway{
		conn:    conn,
		forward: []string{"authorization", "x-request-id", "traceparent", "tracestate", "baggage"},
		maxBody: 4 << 20,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(g)
		}
	}
	return g, nil
}

// Handle 注册一条 HTTP 路由到 gRPC 方法。
// grpcMethod 形如 "pkg.Service/Method" 或 "pkg.Service.Method"。
// path 支持 {field} 占位符，字段名使用 proto JSON 名或 proto 名。
func (g *Gateway) Handle(httpMethod, path, grpcMethod string) error {
	if g.registered {
		return errors.New("grpcx: gateway already registered")
	}
	httpMethod = strings.ToUpper(strings.TrimSpace(httpMethod))
	switch httpMethod {
	case http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
	default:
		return fmt.Errorf("grpcx: unsupported http method %q", httpMethod)
	}
	path = strings.TrimSpace(path)
	if !strings.HasPrefix(path, "/") {
		return errors.New("grpcx: gateway path must start with /")
	}
	params, err := parseGatewayParams(path)
	if err != nil {
		return err
	}
	desc, err := resolveGRPCMethod(grpcMethod)
	if err != nil {
		return err
	}
	if desc.IsStreamingClient() || desc.IsStreamingServer() {
		return fmt.Errorf("grpcx: gateway supports unary methods only: %s", desc.FullName())
	}
	for _, existing := range g.routes {
		if existing.method == httpMethod && existing.path == path {
			return fmt.Errorf("grpcx: duplicate route %s %s", httpMethod, path)
		}
	}
	service := desc.Parent().FullName()
	g.routes = append(g.routes, gatewayRoute{
		method: httpMethod, path: path, params: params,
		fullPath: "/" + string(service) + "/" + string(desc.Name()),
		desc:     desc,
	})
	return nil
}

// Register 将全部路由挂载到 router；只能在 Handle 之后调用一次。
func (g *Gateway) Register(router *httpx.Router) error {
	if router == nil {
		return errors.New("grpcx: gateway router required")
	}
	if g.registered {
		return errors.New("grpcx: gateway already registered")
	}
	if len(g.routes) == 0 {
		return errors.New("grpcx: no gateway routes")
	}
	existing := map[string]bool{}
	for _, route := range router.Routes() {
		existing[route.Method+" "+route.Pattern] = true
	}
	for _, route := range g.routes {
		if existing[route.method+" "+route.path] {
			return fmt.Errorf("grpcx: route %s %s already exists", route.method, route.path)
		}
	}
	for _, route := range g.routes {
		handler := g.handler(route)
		switch route.method {
		case http.MethodGet:
			router.GET(route.path, handler)
		case http.MethodPost:
			router.POST(route.path, handler)
		case http.MethodPut:
			router.PUT(route.path, handler)
		case http.MethodPatch:
			router.PATCH(route.path, handler)
		case http.MethodDelete:
			router.DELETE(route.path, handler)
		default:
			return fmt.Errorf("grpcx: unsupported http method %s", route.method)
		}
	}
	g.registered = true
	return nil
}

func (g *Gateway) handler(route gatewayRoute) httpx.HandlerFunc {
	return func(c *httpx.Ctx) error {
		var body []byte
		if c.R.Body != nil {
			data, err := io.ReadAll(io.LimitReader(c.R.Body, g.maxBody+1))
			if err != nil {
				return errorsx.Wrap(err, errorsx.CodeBadRequest, "read request body")
			}
			if int64(len(data)) > g.maxBody {
				return errorsx.New(errorsx.CodeBadRequest, "request body too large")
			}
			body = data
		}
		request := dynamicpb.NewMessage(route.desc.Input())
		if len(strings.TrimSpace(string(body))) > 0 {
			if err := (protojson.UnmarshalOptions{}).Unmarshal(body, request); err != nil {
				return errorsx.Wrap(err, errorsx.CodeValidation, "invalid json request")
			}
		}
		for _, name := range route.params {
			value := c.Param(name)
			if value == "" {
				continue
			}
			if err := setGatewayField(request, name, value); err != nil {
				return errorsx.Wrap(err, errorsx.CodeValidation, "invalid path parameter")
			}
		}
		paramSet := map[string]bool{}
		for _, name := range route.params {
			paramSet[name] = true
		}
		for name, values := range c.R.URL.Query() {
			if paramSet[name] || len(values) == 0 {
				continue
			}
			for _, value := range values {
				if err := setGatewayField(request, name, value); err != nil {
					return errorsx.Wrap(err, errorsx.CodeValidation, "invalid query parameter")
				}
			}
		}
		ctx := c.R.Context()
		if md := forwardMetadata(c.R.Header, g.forward); len(md) > 0 {
			ctx = metadata.NewOutgoingContext(ctx, md)
		}
		response := dynamicpb.NewMessage(route.desc.Output())
		if err := g.conn.Invoke(ctx, route.fullPath, request, response); err != nil {
			return gatewayError(err)
		}
		data, err := (protojson.MarshalOptions{EmitUnpopulated: true}).Marshal(response)
		if err != nil {
			return errorsx.Wrap(err, errorsx.CodeInternal, "marshal grpc response")
		}
		if g.envelope {
			return c.JSON(http.StatusOK, map[string]any{
				"code": errorsx.CodeOK, "msg": "ok", "data": json.RawMessage(data),
			})
		}
		return c.JSON(http.StatusOK, json.RawMessage(data))
	}
}

func parseGatewayParams(path string) ([]string, error) {
	var params []string
	seen := map[string]bool{}
	for i := 0; i < len(path); i++ {
		if path[i] != '{' {
			continue
		}
		end := strings.IndexByte(path[i+1:], '}')
		if end < 0 {
			return nil, fmt.Errorf("grpcx: unclosed path parameter in %s", path)
		}
		name := path[i+1 : i+1+end]
		if name == "" || strings.ContainsAny(name, "/{}") {
			return nil, fmt.Errorf("grpcx: invalid path parameter %q", name)
		}
		if seen[name] {
			return nil, fmt.Errorf("grpcx: duplicate path parameter %q", name)
		}
		seen[name] = true
		params = append(params, name)
		i += end + 1
	}
	return params, nil
}

func resolveGRPCMethod(value string) (protoreflect.MethodDescriptor, error) {
	value = strings.Trim(strings.TrimSpace(value), "/")
	var service, method string
	if index := strings.IndexByte(value, '/'); index >= 0 {
		service, method = value[:index], value[index+1:]
	} else if index := strings.LastIndexByte(value, '.'); index >= 0 {
		service, method = value[:index], value[index+1:]
	}
	if service == "" || method == "" {
		return nil, fmt.Errorf("grpcx: invalid grpc method %q", value)
	}
	desc, err := protoregistry.GlobalFiles.FindDescriptorByName(protoreflect.FullName(service))
	if err != nil {
		return nil, fmt.Errorf("grpcx: service %s not found: %w", service, err)
	}
	serviceDesc, ok := desc.(protoreflect.ServiceDescriptor)
	if !ok {
		return nil, fmt.Errorf("grpcx: %s is not a service", service)
	}
	methodDesc := serviceDesc.Methods().ByName(protoreflect.Name(method))
	if methodDesc == nil {
		return nil, fmt.Errorf("grpcx: method %s not found in %s", method, service)
	}
	return methodDesc, nil
}

func setGatewayField(message protoreflect.Message, name, value string) error {
	fields := message.Descriptor().Fields()
	field := fields.ByJSONName(name)
	if field == nil {
		field = fields.ByName(protoreflect.Name(name))
	}
	if field == nil {
		return fmt.Errorf("unknown field %q", name)
	}
	if field.IsList() {
		list := message.Mutable(field).List()
		item, err := gatewayValue(field, value)
		if err != nil {
			return err
		}
		list.Append(item)
		return nil
	}
	parsed, err := gatewayValue(field, value)
	if err != nil {
		return err
	}
	message.Set(field, parsed)
	return nil
}

func gatewayValue(field protoreflect.FieldDescriptor, value string) (protoreflect.Value, error) {
	switch field.Kind() {
	case protoreflect.StringKind:
		return protoreflect.ValueOfString(value), nil
	case protoreflect.BytesKind:
		return protoreflect.ValueOfBytes([]byte(value)), nil
	case protoreflect.BoolKind:
		parsed, err := strconv.ParseBool(value)
		return protoreflect.ValueOfBool(parsed), err
	case protoreflect.Int32Kind, protoreflect.Sint32Kind, protoreflect.Sfixed32Kind:
		parsed, err := strconv.ParseInt(value, 10, 32)
		return protoreflect.ValueOfInt32(int32(parsed)), err
	case protoreflect.Int64Kind, protoreflect.Sint64Kind, protoreflect.Sfixed64Kind:
		parsed, err := strconv.ParseInt(value, 10, 64)
		return protoreflect.ValueOfInt64(parsed), err
	case protoreflect.Uint32Kind, protoreflect.Fixed32Kind:
		parsed, err := strconv.ParseUint(value, 10, 32)
		return protoreflect.ValueOfUint32(uint32(parsed)), err
	case protoreflect.Uint64Kind, protoreflect.Fixed64Kind:
		parsed, err := strconv.ParseUint(value, 10, 64)
		return protoreflect.ValueOfUint64(parsed), err
	case protoreflect.FloatKind:
		parsed, err := strconv.ParseFloat(value, 32)
		return protoreflect.ValueOfFloat32(float32(parsed)), err
	case protoreflect.DoubleKind:
		parsed, err := strconv.ParseFloat(value, 64)
		return protoreflect.ValueOfFloat64(parsed), err
	case protoreflect.EnumKind:
		if enumValue := field.Enum().Values().ByName(protoreflect.Name(value)); enumValue != nil {
			return protoreflect.ValueOfEnum(enumValue.Number()), nil
		}
		parsed, err := strconv.ParseInt(value, 10, 32)
		return protoreflect.ValueOfEnum(protoreflect.EnumNumber(parsed)), err
	case protoreflect.MessageKind, protoreflect.GroupKind:
		msg := dynamicpb.NewMessage(field.Message())
		if err := (protojson.UnmarshalOptions{}).Unmarshal([]byte(value), msg); err != nil {
			return protoreflect.Value{}, err
		}
		return protoreflect.ValueOfMessage(msg), nil
	default:
		return protoreflect.Value{}, fmt.Errorf("unsupported field kind %s", field.Kind())
	}
}

func forwardMetadata(header http.Header, names []string) metadata.MD {
	md := metadata.MD{}
	for _, name := range names {
		for _, value := range header.Values(name) {
			md.Append(strings.ToLower(name), value)
		}
	}
	return md
}

func gatewayError(err error) error {
	statusErr, ok := status.FromError(err)
	if !ok {
		return errorsx.Wrap(err, errorsx.CodeInternal, "grpc call failed")
	}
	message := statusErr.Message()
	if message == "" {
		message = statusErr.Code().String()
	}
	switch statusErr.Code() {
	case codes.InvalidArgument, codes.OutOfRange:
		return errorsx.New(errorsx.CodeValidation, message)
	case codes.Unauthenticated:
		return errorsx.New(errorsx.CodeUnauthorized, message)
	case codes.PermissionDenied:
		return errorsx.New(errorsx.CodeForbidden, message)
	case codes.NotFound, codes.Unimplemented:
		return errorsx.New(errorsx.CodeNotFound, message)
	case codes.AlreadyExists, codes.Aborted:
		return errorsx.New(errorsx.CodeConflict, message)
	case codes.ResourceExhausted:
		return errorsx.New(errorsx.CodeTooManyRequests, message)
	case codes.DeadlineExceeded:
		return errorsx.New(errorsx.CodeTimeout, message)
	case codes.Unavailable:
		return errorsx.New(errorsx.CodeUnavailable, message)
	case codes.Canceled, codes.FailedPrecondition:
		return errorsx.New(errorsx.CodeBadRequest, message)
	default:
		return errorsx.New(errorsx.CodeInternal, message)
	}
}
