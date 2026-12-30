package tencent

import (
	"strings"
	"testing"
)

func configTestEnv(t *testing.T) {
	t.Helper()
	t.Setenv("SUI_CVM_ZONE", "ap-guangzhou-3")
	t.Setenv("SUI_CVM_TYPE", "S5.MEDIUM4")
	t.Setenv("SUI_CVM_IMAGE", "img-demo0001")
	t.Setenv("SUI_CVM_VPC", "vpc-demo0002")
	t.Setenv("SUI_CVM_SUBNET", "subnet-demo0003")
	t.Setenv("SUI_CVM_SG", "sg-demo0004")
	t.Setenv("SUI_CVM_MAX_PRICE", "0.1200")
	t.Setenv("SUI_CVM_MINUTES", "2")
	t.Setenv("SUI_CVM_RESERVE_FEN", "12")
	t.Setenv("SUI_CVM_DAILY_FEN", "100")
}

func TestConfigMapping(t *testing.T) {
	configTestEnv(t)
	want := Plan{Region: "ap-guangzhou", Zone: "ap-guangzhou-3", InstanceType: "S5.MEDIUM4",
		ImageID: "img-demo0001", VpcID: "vpc-demo0002", SubnetID: "subnet-demo0003",
		SecurityGroupID: "sg-demo0004", MaxPrice: "0.1200", Minutes: 2}
	for _, region := range []string{"", want.Region} {
		p, reserve, daily, err := Config(region)
		if err != nil || p != want || reserve != 12 || daily != 100 {
			t.Fatalf("unexpected config: %+v %d %d %v", p, reserve, daily, err)
		}
	}

	t.Setenv("SUI_CVM_ZONE", "ap-shanghai-fsi-10")
	t.Setenv("SUI_CVM_TYPE", "S5.16XLARGE256")
	t.Setenv("SUI_CVM_MINUTES", "60")
	t.Setenv("SUI_CVM_MAX_PRICE", "0.000001")
	t.Setenv("SUI_CVM_DAILY_FEN", "12")
	p, reserve, daily, err := Config("")
	if err != nil || p.Region != "ap-shanghai-fsi" || p.Minutes != 60 || p.MaxPrice != "0.000001" ||
		reserve != 12 || daily != reserve || p.Token != "" {
		t.Fatal(p, reserve, daily, err)
	}
	for _, region := range []string{"ap-shanghai", "ap-shanghai-fsi-10", "ap-guangzhou", " ap-shanghai-fsi", " "} {
		if p, r, d, err := Config(region); err == nil || p != (Plan{}) || r != 0 || d != 0 {
			t.Fatal("accepted incorrect region or exposed partial config")
		}
	}
}

func TestConfigValuesIndependentOfEnvironment(t *testing.T) {
	configTestEnv(t)
	v := EnvConfig()
	v.Zone, v.MaxPrice, v.Minutes = "ap-shanghai-fsi-1", "1.000010", 60
	v.ReserveFen, v.DailyFen = 40, 2147483647
	p, reserve, daily, err := v.Parse("ap-shanghai-fsi")
	if err != nil || p.Token != "" || p.MaxPrice != "1.000010" || p.Minutes != 60 || reserve != 40 || daily != 2147483647 {
		t.Fatal("unexpected manual configuration")
	}
	original, r, d, err := Config("ap-guangzhou")
	if err != nil || original.MaxPrice != "0.1200" || r != 12 || d != 100 {
		t.Fatal("parsing manual settings changed the deployment plan")
	}
	overflow := int64(1) << 31
	for _, invalid := range []func(*ConfigValues){
		func(c *ConfigValues) { c.Zone = "ap-shanghai-1" },
		func(c *ConfigValues) { c.SubnetID = "subnet-../x" },
		func(c *ConfigValues) { c.MaxPrice = "1e2" },
		func(c *ConfigValues) { c.ReserveFen = -1 },
		func(c *ConfigValues) { c.DailyFen = 39 },
		func(c *ConfigValues) { c.DailyFen = int(overflow) },
		func(c *ConfigValues) { c.ReserveFen = int(overflow) },
	} {
		bad := v
		invalid(&bad)
		if plan, r, d, err := bad.Parse("ap-shanghai-fsi"); err == nil || plan != (Plan{}) || r != 0 || d != 0 {
			t.Fatal("accepted invalid manual settings or disclosed a partial plan")
		}
	}
}

func TestConfigRejectsInvalidFields(t *testing.T) {
	configTestEnv(t)
	cases := map[string][]string{
		"ZONE":        {"ap-shanghai", "ap-shanghai-0", "ap-shanghai-01", "ap-shanghai-1-2", "ap--x-3", "AP-test-1", "ap-x-1\n", "ap-" + strings.Repeat("a", 64) + "-1"},
		"TYPE":        {"MEDIUM4", "S5..MEDIUM4", "S5.MEDIUM4 extra", "S5.4", "S5.MEDIUM4/"},
		"IMAGE":       {"img-", "vpc-demo0001", "img-../other", "img-" + strings.Repeat("a", 33)},
		"VPC":         {"vpc-", "img-demo0001", "vpc-demo!"},
		"SUBNET":      {"subnet-", "subnet-a,b", "subnet-全角"},
		"SG":          {"sg-", "sg-a,sg-b", "sg-a\n"},
		"MAX_PRICE":   {"0", "0.000000", "NaN", "Inf", "+1", "-1", "00.1", "1e2", "1.", ".1", "0.0000001", "100000000", "0.1\n"},
		"MINUTES":     {"1", "61", "-3", "2.0", "1e1", "+2", "02", "２"},
		"RESERVE_FEN": {"0", "-1", "1.2", "012", "101", "2147483648"},
		"DAILY_FEN":   {"0", "-1", "11", "100.0", "1e2", "2147483648", "999999999999999999999"},
	}
	for field, values := range cases {
		t.Run(field, func(t *testing.T) {
			key := "SUI_CVM_" + field
			const marker = "invalid/value-to-redact"
			for _, value := range append(values, "", " ", marker) {
				t.Setenv(key, value)
				p, r, d, err := Config("")
				if err == nil || !strings.Contains(err.Error(), key) || strings.Contains(err.Error(), marker) ||
					p != (Plan{}) || r != 0 || d != 0 {
					t.Errorf("invalid %s returned %+v %d %d %v", key, p, r, d, err)
				}
			}
		})
	}
}
