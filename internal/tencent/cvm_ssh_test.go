package tencent

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"testing"
)

type sshCVMStub struct {
	action string
	params map[string]any
	reply  any
}

func (s *sshCVMStub) Call(ctx context.Context, service, action string, params map[string]any, out any) error {
	if ctx.Err() != nil || service != "cvm" || action != s.action || s.params != nil {
		return errors.New("unexpected CVM call")
	}
	s.params = params
	raw, err := json.Marshal(s.reply)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, out)
}

func sshTestPlan(t *testing.T) Plan {
	t.Helper()
	configTestEnv(t)
	p, _, _, err := Config("")
	if err != nil {
		t.Fatal(err)
	}
	p.Token = "abcd0123abcd0123abcd0123"
	p.Transport, p.SSHKeyID = "ssh", "skey-demo01"
	return p
}

func TestSSHLaunchSettings(t *testing.T) {
	p := sshTestPlan(t)
	for _, mode := range []string{"ssh", "tat", ""} {
		p.Transport = mode
		f := &sshCVMStub{action: "RunInstances", reply: map[string]any{"InstanceIdSet": []string{tatTestVM}}}
		id, err := Launch(t.Context(), f, p)
		if err != nil || id != tatTestVM || f.params["ClientToken"] != p.Token || f.params["InstanceName"] != p.Token ||
			f.params["InstanceCount"] != 1 || f.params["InstanceChargeType"] != cvmSpot ||
			!reflect.DeepEqual(f.params["InternetAccessible"], map[string]any{"PublicIpAssigned": false, "InternetMaxBandwidthOut": 0}) {
			t.Fatal("unexpected purchase settings")
		}
		var want any
		if mode == "ssh" {
			want = map[string]any{"KeyIds": []string{p.SSHKeyID}}
		}
		if !reflect.DeepEqual(f.params["LoginSettings"], want) {
			t.Fatal("unexpected login settings")
		}
	}
	f := &sshCVMStub{action: "RunInstances"}
	for _, mode := range []string{"ssh", "invalid"} {
		p.Transport, p.SSHKeyID = mode, "invalid"
		if _, err := Launch(t.Context(), f, p); err == nil || f.params != nil {
			t.Fatal("invalid settings reached CVM")
		}
	}
}

func TestSSHAddressRequiresOwnedPrivateCVM(t *testing.T) {
	p := sshTestPlan(t)
	valid := map[string]any{
		"InstanceId": tatTestVM, "InstanceName": p.Token, "InstanceState": "RUNNING",
		"InstanceChargeType": cvmSpot, "InstanceType": p.InstanceType, "ImageId": p.ImageID,
		"Placement":           map[string]string{"Zone": p.Zone},
		"VirtualPrivateCloud": map[string]string{"VpcId": p.VpcID, "SubnetId": p.SubnetID},
		"SecurityGroupIds":    []string{p.SecurityGroupID}, "LoginSettings": map[string]any{"KeyIds": []string{p.SSHKeyID}},
		"PrivateIpAddresses": []string{"172.16.1.8"}, "PublicIpAddresses": []string{},
	}
	check := func(vm map[string]any, want bool) {
		t.Helper()
		f := &sshCVMStub{action: "DescribeInstances", reply: map[string]any{"TotalCount": 1, "InstanceSet": []any{vm}}}
		got, err := SSHAddress(t.Context(), f, tatTestVM, p)
		if (err == nil) != want || got.IsValid() != want || (want && got.String() != "172.16.1.8") ||
			!reflect.DeepEqual(f.params, map[string]any{"InstanceIds": []string{tatTestVM}}) {
			t.Fatal("incorrect SSH target decision")
		}
	}
	check(valid, true)
	for field, bad := range map[string]any{
		"InstanceId": "ins-other", "InstanceName": "other", "InstanceChargeType": "POSTPAID_BY_HOUR",
		"InstanceState": "SHUTDOWN", "InstanceType": "OTHER.SMALL", "ImageId": "img-other",
		"Placement": nil, "VirtualPrivateCloud": map[string]string{"VpcId": p.VpcID, "SubnetId": "subnet-other"},
		"SecurityGroupIds": []string{p.SecurityGroupID, "sg-other"}, "LoginSettings": map[string]any{"KeyIds": []string{"skey-other"}},
		"PrivateIpAddresses": []string{"10.0.0.1", "10.0.0.2"}, "PublicIpAddresses": []string{"203.0.113.5"},
		"IPv6Addresses": []string{"2001:db8::1"},
	} {
		t.Run(field, func(t *testing.T) {
			saved := valid[field]
			valid[field] = bad
			defer func() { valid[field] = saved }()
			check(valid, false)
		})
	}
	for _, bad := range []string{"", "localhost", "127.0.0.1", "169.254.169.254", "100.64.0.1", "0.0.0.0", "172.32.0.1", "203.0.113.1", "::1", "::ffff:10.0.0.1", "fd00::1", "10.0.0.1:22"} {
		valid["PrivateIpAddresses"] = []string{bad}
		check(valid, false)
	}
}
