// Package tencent only talks to fixed Tencent Cloud CVM and TAT endpoints.
package tencent

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/common"
	tchttp "github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/common/http"
	"github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/common/profile"
	"net/http"
	"time"
)

type API interface {
	Call(ctx context.Context, service, action string, params map[string]any, out any) error
}
type Plan struct {
	Region, Zone, InstanceType, ImageID, VpcID, SubnetID, SecurityGroupID, MaxPrice, Token string
	Minutes                                                                                int
	Transport                                                                              string `json:",omitempty"`
	SSHKeyID                                                                               string `json:"-"` // launch only, not needed for recovery
}

type client struct {
	credentials *common.Credential
	region      string
	transport   http.RoundTripper
}

func New(id, key, region string) API {
	return &client{common.NewCredential(id, key), region, http.DefaultTransport}
}

func (c *client) Call(ctx context.Context, service, action string, params map[string]any, out any) error {
	version := "2017-03-12"
	switch service {
	case "tat":
		version = "2020-10-28"
	case "cvm":
	default:
		return errors.New("unsupported cloud service")
	}
	cfg := profile.NewClientProfile()
	cfg.HttpProfile.Endpoint = service + ".tencentcloudapi.com"
	cfg.HttpProfile.ReqTimeout = 12
	// Never follow a redirect, retry a purchase, or log SDK payloads.
	sdk := common.NewCommonClient(c.credentials, c.region, cfg).WithHttpTransport(noRedirect{c.transport, cfg.HttpProfile.Endpoint})
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	req := tchttp.NewCommonRequest(service, version, action)
	req.SetContext(ctx)
	if err := req.SetActionParameters(params); err != nil {
		return errors.New("invalid cloud parameters")
	}
	res := tchttp.NewCommonResponse()
	if err := sdk.Send(req, res); err != nil {
		return errors.New("cloud request failed")
	}
	var body struct{ Response json.RawMessage }
	if json.Unmarshal(res.GetBody(), &body) != nil || len(body.Response) == 0 || body.Response[0] != '{' {
		return errors.New("invalid cloud response")
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(body.Response, out)
}

type noRedirect struct {
	next http.RoundTripper
	host string
}

func (t noRedirect) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Scheme != "https" || r.URL.Host != t.host {
		return nil, errors.New("unexpected cloud endpoint")
	}
	resp, err := t.next.RoundTrip(r)
	if err == nil && resp.StatusCode >= 300 && resp.StatusCode < 400 {
		resp.Body.Close()
		return nil, errors.New("cloud redirect rejected")
	}
	return resp, err
}
