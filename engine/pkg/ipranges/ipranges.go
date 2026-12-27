// Package ipranges reads ranges of IP addresses from settings.
package ipranges

import (
	"fmt"
	"net/netip"
	"slices"
	"strings"
)

// Ranges is any number of ranges of addresses.
type Ranges []netip.Prefix

// Parse reads the value of a setting: ranges such as 10.0.0.0/8, and single addresses. It
// returns what is wrong with them, with the name of the setting.
func Parse(setting string, values []string) (ranges Ranges, problems []string) {
	for _, s := range values {
		s = strings.TrimSpace(s)
		p, err := netip.ParsePrefix(s)
		if addr, addrErr := netip.ParseAddr(s); addrErr == nil {
			p, err = netip.PrefixFrom(addr, addr.BitLen()), nil
		}
		switch {
		case err != nil:
			problems = append(problems, fmt.Sprintf("%s has %q, which isn't an address or a range such as 10.0.0.0/8.", setting, s))
		case p.Bits() == 0:
			problems = append(problems, fmt.Sprintf("%s has %s, which is every address. Name only those that you mean.", setting, s))
		default:
			ranges = append(ranges, p)
		}
	}
	return ranges, problems
}

// Must is Parse for ranges in the code.
func Must(values ...string) Ranges {
	ranges, problems := Parse("the code", values)
	if problems != nil {
		panic(problems[0])
	}
	return ranges
}

// Contain says whether an address is in one of the ranges.
func (r Ranges) Contain(addr netip.Addr) bool {
	return slices.ContainsFunc(r, func(p netip.Prefix) bool { return p.Contains(addr) })
}
