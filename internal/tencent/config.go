package tencent

import (
	"errors"
	"os"
	"regexp"
	"strconv"
	"strings"
)

// Local syntax limits only. Resource existence, placement and prices still
// need to be checked by the caller before any purchase.
var (
	configZone  = regexp.MustCompile(`^([a-z]{2}(-[a-z][a-z0-9]*)+)-[1-9][0-9]{0,2}$`)
	configType  = regexp.MustCompile(`^[A-Z][A-Za-z0-9]{0,15}\.[0-9]{0,3}[A-Z][A-Z0-9]{0,27}$`)
	configID    = regexp.MustCompile(`^[a-z0-9]{1,32}$`)
	configPrice = regexp.MustCompile(`^(0|[1-9][0-9]{0,7})(\.[0-9]{1,6})?$`)
)

// ConfigValues is the complete, non-credential input for one spot plan.
// There is no way to supply a purchase token, endpoint or target host here.
type ConfigValues struct {
	Zone, InstanceType, ImageID, VpcID, SubnetID, SecurityGroupID, MaxPrice string
	Minutes, ReserveFen, DailyFen                                           int
}

func EnvConfig() ConfigValues {
	return ConfigValues{
		Zone: os.Getenv("SUI_CVM_ZONE"), InstanceType: os.Getenv("SUI_CVM_TYPE"),
		ImageID: os.Getenv("SUI_CVM_IMAGE"), VpcID: os.Getenv("SUI_CVM_VPC"),
		SubnetID: os.Getenv("SUI_CVM_SUBNET"), SecurityGroupID: os.Getenv("SUI_CVM_SG"),
		MaxPrice: os.Getenv("SUI_CVM_MAX_PRICE"), Minutes: configPositiveInt("SUI_CVM_MINUTES"),
		ReserveFen: configPositiveInt("SUI_CVM_RESERVE_FEN"), DailyFen: configPositiveInt("SUI_CVM_DAILY_FEN"),
	}
}

// Config validates the ten required CVM settings without making API calls.
func Config(region string) (Plan, int, int, error) {
	return EnvConfig().Parse(region)
}

// The caller owns the enable switch and generates a token per purchase intent.
// Errors identify settings only and never return a partial plan or budget.
func (v ConfigValues) Parse(region string) (p Plan, reserveFen, dailyFen int, err error) {
	zone := v.Zone
	if len(zone) > 63 {
		return Plan{}, 0, 0, errors.New("SUI_CVM_ZONE 超过长度限制")
	}
	match := configZone.FindStringSubmatch(zone)
	if match == nil || (region != "" && region != match[1]) {
		return Plan{}, 0, 0, errors.New("SUI_CVM_ZONE 缺失、格式无效或与地域不符")
	}

	instanceType := v.InstanceType
	if !configType.MatchString(instanceType) {
		return Plan{}, 0, 0, errors.New("SUI_CVM_TYPE 缺失或格式无效")
	}
	p.Region, p.Zone, p.InstanceType = match[1], zone, instanceType
	for _, field := range []struct {
		key, prefix, value string
		dst                *string
	}{
		{"SUI_CVM_IMAGE", "img-", v.ImageID, &p.ImageID},
		{"SUI_CVM_VPC", "vpc-", v.VpcID, &p.VpcID},
		{"SUI_CVM_SUBNET", "subnet-", v.SubnetID, &p.SubnetID},
		{"SUI_CVM_SG", "sg-", v.SecurityGroupID, &p.SecurityGroupID},
	} {
		suffix, ok := strings.CutPrefix(field.value, field.prefix)
		if !ok || !configID.MatchString(suffix) {
			return Plan{}, 0, 0, errors.New(field.key + " 缺失或资源 ID 格式无效")
		}
		*field.dst = field.value
	}

	// Keep the exact decimal spelling, including any trailing zeroes.
	price := v.MaxPrice
	if !configPrice.MatchString(price) || strings.Trim(price, "0.") == "" {
		return Plan{}, 0, 0, errors.New("SUI_CVM_MAX_PRICE 必须为正十进制价格，整数最多 8 位，小数最多 6 位")
	}
	p.MaxPrice = price
	minutes := v.Minutes
	if minutes < 2 || minutes > 60 {
		return Plan{}, 0, 0, errors.New("SUI_CVM_MINUTES 必须为 2 至 60 的整数")
	}
	p.Minutes = minutes
	reserveFen = v.ReserveFen
	if reserveFen <= 0 || reserveFen > 2147483647 {
		return Plan{}, 0, 0, errors.New("SUI_CVM_RESERVE_FEN 必须为正整数分且不超过 2147483647")
	}
	dailyFen = v.DailyFen
	if dailyFen <= 0 || dailyFen > 2147483647 {
		return Plan{}, 0, 0, errors.New("SUI_CVM_DAILY_FEN 必须为正整数分且不超过 2147483647")
	}
	if dailyFen < reserveFen {
		return Plan{}, 0, 0, errors.New("SUI_CVM_DAILY_FEN 不能低于 SUI_CVM_RESERVE_FEN")
	}
	return p, reserveFen, dailyFen, nil
}

// Zero signals an invalid canonical decimal. Use a portable signed-int bound.
func configPositiveInt(key string) int {
	s := os.Getenv(key)
	if s == "" || len(s) > 10 || s[0] == '0' {
		return 0
	}
	n, err := strconv.ParseUint(s, 10, 31)
	if err != nil {
		return 0
	}
	return int(n)
}
