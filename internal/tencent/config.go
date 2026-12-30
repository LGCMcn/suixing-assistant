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

// Config validates the ten required CVM settings without making API calls.
// The caller owns the enable switch and generates a token per purchase intent.
// Errors identify settings only and never return a partial plan or budget.
func Config(region string) (p Plan, reserveFen, dailyFen int, err error) {
	zone := os.Getenv("SUI_CVM_ZONE")
	if len(zone) > 63 {
		return Plan{}, 0, 0, errors.New("SUI_CVM_ZONE 超过长度限制")
	}
	match := configZone.FindStringSubmatch(zone)
	if match == nil || (region != "" && region != match[1]) {
		return Plan{}, 0, 0, errors.New("SUI_CVM_ZONE 缺失、格式无效或与地域不符")
	}

	instanceType := os.Getenv("SUI_CVM_TYPE")
	if !configType.MatchString(instanceType) {
		return Plan{}, 0, 0, errors.New("SUI_CVM_TYPE 缺失或格式无效")
	}
	p.Region, p.Zone, p.InstanceType = match[1], zone, instanceType
	for _, field := range []struct {
		key, prefix string
		dst         *string
	}{
		{"SUI_CVM_IMAGE", "img-", &p.ImageID},
		{"SUI_CVM_VPC", "vpc-", &p.VpcID},
		{"SUI_CVM_SUBNET", "subnet-", &p.SubnetID},
		{"SUI_CVM_SG", "sg-", &p.SecurityGroupID},
	} {
		value := os.Getenv(field.key)
		suffix, ok := strings.CutPrefix(value, field.prefix)
		if !ok || !configID.MatchString(suffix) {
			return Plan{}, 0, 0, errors.New(field.key + " 缺失或资源 ID 格式无效")
		}
		*field.dst = value
	}

	// Keep the exact decimal spelling, including any trailing zeroes.
	price := os.Getenv("SUI_CVM_MAX_PRICE")
	if !configPrice.MatchString(price) || strings.Trim(price, "0.") == "" {
		return Plan{}, 0, 0, errors.New("SUI_CVM_MAX_PRICE 必须为正十进制价格，整数最多 8 位，小数最多 6 位")
	}
	p.MaxPrice = price
	minutes := configPositiveInt("SUI_CVM_MINUTES")
	if minutes < 2 || minutes > 60 {
		return Plan{}, 0, 0, errors.New("SUI_CVM_MINUTES 必须为 2 至 60 的整数")
	}
	p.Minutes = minutes
	reserveFen = configPositiveInt("SUI_CVM_RESERVE_FEN")
	if reserveFen == 0 {
		return Plan{}, 0, 0, errors.New("SUI_CVM_RESERVE_FEN 必须为正整数分且不超过 2147483647")
	}
	dailyFen = configPositiveInt("SUI_CVM_DAILY_FEN")
	if dailyFen == 0 {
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
