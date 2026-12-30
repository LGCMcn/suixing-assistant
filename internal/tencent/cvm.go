package tencent

import (
	"context"
	"errors"
	"net/netip"
	"regexp"
	"strings"
)

const cvmSpot = "SPOTPAID"

var (
	cvmToken    = regexp.MustCompile("^[0-9a-fA-F]{24}$")
	cvmPrice    = regexp.MustCompile("^[0-9]+([.][0-9]+)?$")
	cvmID       = regexp.MustCompile("^ins-[a-z0-9]+$")
	cvmSSHKeyID = regexp.MustCompile("^skey-[a-z0-9]{1,32}$")
)

func ValidSSHKeyID(id string) bool { return cvmSSHKeyID.MatchString(id) }

// Launch requests one private spot instance. The caller binds API to the plan's
// region and persists the same random token before making the request.
// An uncertain response must be reconciled with Find, never a new purchase.
func Launch(ctx context.Context, api API, p Plan) (string, error) {
	if !cvmToken.MatchString(p.Token) {
		return "", errors.New("CVM 任务标识必须是 24 位十六进制字符串")
	}
	if !cvmPrice.MatchString(p.MaxPrice) || strings.Trim(p.MaxPrice, "0.") == "" {
		return "", errors.New("CVM 竞价上限必须为正十进制数")
	}
	for _, field := range []string{p.Zone, p.InstanceType, p.ImageID, p.VpcID, p.SubnetID, p.SecurityGroupID} {
		if strings.TrimSpace(field) == "" {
			return "", errors.New("CVM 缺少可用区、机型、镜像或私有网络配置")
		}
	}

	// ActionTimer support for SPOTPAID is unconfirmed. The controller owns
	// the Minutes deadline and must explicitly terminate and verify release.
	params := map[string]any{
		"InstanceCount":      1,
		"InstanceChargeType": cvmSpot,
		"InstanceMarketOptions": map[string]any{
			"MarketType": "spot",
			"SpotOptions": map[string]any{
				"SpotInstanceType": "one-time",
				"MaxPrice":         p.MaxPrice,
			},
		},
		"ClientToken":           p.Token,
		"InstanceName":          p.Token,
		"Placement":             map[string]any{"Zone": p.Zone},
		"InstanceType":          p.InstanceType,
		"ImageId":               p.ImageID,
		"VirtualPrivateCloud":   map[string]any{"VpcId": p.VpcID, "SubnetId": p.SubnetID},
		"SecurityGroupIds":      []string{p.SecurityGroupID},
		"InternetAccessible":    map[string]any{"PublicIpAssigned": false, "InternetMaxBandwidthOut": 0},
		"DisableApiTermination": false,
		"DryRun":                false,
	}
	switch p.Transport {
	case "", "tat":
	case "ssh":
		if !ValidSSHKeyID(p.SSHKeyID) {
			return "", errors.New("CVM 登录密钥 ID 无效")
		}
		params["LoginSettings"] = map[string]any{"KeyIds": []string{p.SSHKeyID}}
	default:
		return "", errors.New("CVM 执行方式无效")
	}
	var out struct{ InstanceIdSet []string }
	if err := api.Call(ctx, "cvm", "RunInstances", params, &out); err != nil {
		return "", err
	}
	if len(out.InstanceIdSet) != 1 || !cvmID.MatchString(out.InstanceIdSet[0]) {
		return "", errors.New("CVM 未返回唯一有效实例 ID，须按任务标识核查")
	}
	return out.InstanceIdSet[0], nil
}

type cvmPage struct {
	TotalCount  *int
	InstanceSet []cvmInstance
}

type cvmInstance struct {
	InstanceId, InstanceName, InstanceState, InstanceChargeType            string
	ImageId, InstanceType                                                  string
	Placement                                                              struct{ Zone string }
	VirtualPrivateCloud                                                    struct{ VpcId, SubnetId string }
	SecurityGroupIds, PrivateIpAddresses, PublicIpAddresses, IPv6Addresses []string
	LoginSettings                                                          struct{ KeyIds []string }
}

// State returns MISSING only for a successful lookup with no instances.
func State(ctx context.Context, api API, id string) (string, error) {
	vm, err := describeInstance(ctx, api, id)
	return vm.InstanceState, err
}

func describeInstance(ctx context.Context, api API, id string) (cvmInstance, error) {
	if !cvmID.MatchString(id) {
		return cvmInstance{}, errors.New("CVM 实例 ID 无效")
	}
	var page cvmPage
	params := map[string]any{"InstanceIds": []string{id}}
	if err := api.Call(ctx, "cvm", "DescribeInstances", params, &page); err != nil {
		return cvmInstance{}, err
	}
	n := len(page.InstanceSet)
	if (page.TotalCount == nil && page.InstanceSet == nil) || (page.TotalCount != nil && *page.TotalCount != n) {
		return cvmInstance{}, errors.New("CVM 实例状态响应不完整")
	}
	if n == 0 {
		return cvmInstance{InstanceState: "MISSING"}, nil
	}
	if n != 1 || page.InstanceSet[0].InstanceId != id || strings.TrimSpace(page.InstanceSet[0].InstanceState) == "" || page.InstanceSet[0].InstanceState == "MISSING" {
		return cvmInstance{}, errors.New("CVM 实例 ID 或状态不匹配")
	}
	return page.InstanceSet[0], nil
}

// Recovery must still work after login credentials have been unmounted or
// network settings have changed. Only the purchase identity authorizes deletion.
var ErrNotOwned = errors.New("CVM 实例与购机记录不符")

func ownedInstance(ctx context.Context, api API, id string, p Plan) (cvmInstance, error) {
	vm, err := describeInstance(ctx, api, id)
	if err != nil || vm.InstanceState == "MISSING" {
		return vm, err
	}
	if !cvmToken.MatchString(p.Token) || vm.InstanceName != p.Token || vm.InstanceChargeType != cvmSpot {
		return cvmInstance{}, ErrNotOwned
	}
	return vm, nil
}

func OwnedState(ctx context.Context, api API, id string, p Plan) (string, error) {
	vm, err := ownedInstance(ctx, api, id, p)
	return vm.InstanceState, err
}

// SSHAddress accepts only the sole private IPv4 of this job's running CVM.
func SSHAddress(ctx context.Context, api API, id string, p Plan) (netip.Addr, error) {
	vm, err := ownedInstance(ctx, api, id, p)
	if err != nil {
		return netip.Addr{}, err
	}
	if p.Transport != "ssh" || !ValidSSHKeyID(p.SSHKeyID) || vm.InstanceState != "RUNNING" ||
		vm.Placement.Zone != p.Zone || vm.ImageId != p.ImageID || vm.InstanceType != p.InstanceType ||
		vm.VirtualPrivateCloud.VpcId != p.VpcID || vm.VirtualPrivateCloud.SubnetId != p.SubnetID ||
		len(vm.SecurityGroupIds) != 1 || vm.SecurityGroupIds[0] != p.SecurityGroupID ||
		len(vm.LoginSettings.KeyIds) != 1 || vm.LoginSettings.KeyIds[0] != p.SSHKeyID ||
		len(vm.PublicIpAddresses) != 0 || len(vm.IPv6Addresses) != 0 || len(vm.PrivateIpAddresses) != 1 {
		return netip.Addr{}, errors.New("CVM 实例或私网配置无法确认")
	}
	ip, err := netip.ParseAddr(vm.PrivateIpAddresses[0])
	if err != nil || !ip.Is4() || !ip.IsPrivate() {
		return netip.Addr{}, errors.New("CVM 私网地址无效")
	}
	return ip, nil
}

// Destroy submits termination for one controller-verified ID. A nil error
// means the request was accepted. The controller still needs to poll State.
func Destroy(ctx context.Context, api API, id string) error {
	if !cvmID.MatchString(id) {
		return errors.New("CVM 实例 ID 无效")
	}
	var out struct{ RequestId string }
	return api.Call(ctx, "cvm", "TerminateInstances", map[string]any{"InstanceIds": []string{id}}, &out)
}

// Find reconciles a lost RunInstances response. The server filter narrows the
// search, but only an exact local comparison across all pages can bind an ID.
func Find(ctx context.Context, api API, p Plan) (string, error) {
	if !cvmToken.MatchString(p.Token) {
		return "", errors.New("CVM 任务标识必须是 24 位十六进制字符串")
	}
	const limit = 100
	var found string
	total := -1
	for offset := 0; ; {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		params := map[string]any{
			"Filters": []map[string]any{{"Name": "instance-name", "Values": []string{p.Token}}},
			"Offset":  offset, "Limit": limit,
		}
		var page cvmPage
		if err := api.Call(ctx, "cvm", "DescribeInstances", params, &page); err != nil {
			return "", err
		}
		n := len(page.InstanceSet)
		if page.TotalCount == nil {
			if offset != 0 || page.InstanceSet == nil || n >= limit {
				return "", errors.New("CVM 查找响应缺少总数")
			}
			total = n
		} else if offset == 0 {
			total = *page.TotalCount
		} else if total != *page.TotalCount {
			return "", errors.New("CVM 查找期间实例数量变化，须重新核查")
		}
		if n > limit || n > total-offset || (n == 0 && offset < total) {
			return "", errors.New("CVM 实例查找分页不完整")
		}
		for _, instance := range page.InstanceSet {
			if instance.InstanceName != p.Token {
				continue
			}
			if found != "" {
				return "", errors.New("CVM 任务名称匹配多个实例，无法确定归属")
			}
			if !cvmID.MatchString(instance.InstanceId) || (instance.InstanceChargeType != "" && instance.InstanceChargeType != cvmSpot) {
				return "", errors.New("CVM 同名实例 ID 或计费模式异常")
			}
			found = instance.InstanceId
		}
		offset += n
		if offset == total {
			return found, nil
		}
	}
}
