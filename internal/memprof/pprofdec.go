package memprof

import (
	"bytes"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
)

// Profile is the part of a pprof profile (profile.proto) the heap
// comparison needs: the samples' values and the functions of their stacks.
// The full format is the one `go tool pprof` reads; this reads what the Go
// runtime writes.
type Profile struct {
	SampleTypes []ValueType
	Samples     []ProfileSample
	// Period is the sampling period: for heap profiles, about one sample
	// every Period bytes allocated (runtime.MemProfileRate).
	Period     int64
	PeriodType ValueType
	TimeNanos  int64

	locations map[uint64][]uint64 // a location's function IDs, innermost first
	functions map[uint64]string   // a function's name
}

// ValueType is a sample value's type and unit, as "inuse_space", "bytes".
type ValueType struct{ Type, Unit string }

// ProfileSample is a stack, innermost location first, and its values.
type ProfileSample struct {
	Locations []uint64
	Values    []int64
}

// ErrBadProfile is returned for data that is not a pprof profile.
var ErrBadProfile = errors.New("memprof: not a pprof profile")

// ParseProfile reads a profile, gzipped as the runtime writes it or not.
func ParseProfile(data []byte) (*Profile, error) {
	if len(data) >= 2 && data[0] == 0x1f && data[1] == 0x8b {
		z, err := gzip.NewReader(bytes.NewReader(data))
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrBadProfile, err)
		}
		if data, err = io.ReadAll(z); err != nil {
			return nil, fmt.Errorf("%w: %v", ErrBadProfile, err)
		}
	}
	p := &Profile{locations: map[uint64][]uint64{}, functions: map[uint64]string{}}
	var (
		strs       []string
		typeIdx    [][2]int64
		periodType [2]int64
		funcNames  = map[uint64]int64{}
	)
	d := decoder{b: data}
	for !d.done() {
		num, typ, err := d.field()
		if err != nil {
			return nil, err
		}
		switch {
		case num == 1 && typ == 2: // sample_type
			b, err := d.bytes()
			if err != nil {
				return nil, err
			}
			vt, err := valueType(b)
			if err != nil {
				return nil, err
			}
			typeIdx = append(typeIdx, vt)
		case num == 2 && typ == 2: // sample
			b, err := d.bytes()
			if err != nil {
				return nil, err
			}
			s, err := sample(b)
			if err != nil {
				return nil, err
			}
			p.Samples = append(p.Samples, s)
		case num == 4 && typ == 2: // location
			b, err := d.bytes()
			if err != nil {
				return nil, err
			}
			id, funcs, err := location(b)
			if err != nil {
				return nil, err
			}
			p.locations[id] = funcs
		case num == 5 && typ == 2: // function
			b, err := d.bytes()
			if err != nil {
				return nil, err
			}
			id, name, err := function(b)
			if err != nil {
				return nil, err
			}
			funcNames[id] = name
		case num == 6 && typ == 2: // string_table
			b, err := d.bytes()
			if err != nil {
				return nil, err
			}
			strs = append(strs, string(b))
		case num == 9 && typ == 0:
			v, err := d.varint()
			if err != nil {
				return nil, err
			}
			p.TimeNanos = int64(v)
		case num == 11 && typ == 2:
			b, err := d.bytes()
			if err != nil {
				return nil, err
			}
			if periodType, err = valueType(b); err != nil {
				return nil, err
			}
		case num == 12 && typ == 0:
			v, err := d.varint()
			if err != nil {
				return nil, err
			}
			p.Period = int64(v)
		default:
			if err := d.skip(typ); err != nil {
				return nil, err
			}
		}
	}
	str := func(i int64) (string, error) {
		if i < 0 || int(i) >= len(strs) {
			return "", fmt.Errorf("%w: string %d out of range", ErrBadProfile, i)
		}
		return strs[i], nil
	}
	if len(strs) == 0 || strs[0] != "" {
		return nil, fmt.Errorf("%w: no string table", ErrBadProfile)
	}
	for _, t := range typeIdx {
		a, err := str(t[0])
		if err != nil {
			return nil, err
		}
		b, err := str(t[1])
		if err != nil {
			return nil, err
		}
		p.SampleTypes = append(p.SampleTypes, ValueType{a, b})
	}
	var err error
	if p.PeriodType.Type, err = str(periodType[0]); err != nil {
		return nil, err
	}
	if p.PeriodType.Unit, err = str(periodType[1]); err != nil {
		return nil, err
	}
	for id, i := range funcNames {
		if p.functions[id], err = str(i); err != nil {
			return nil, err
		}
	}
	for _, s := range p.Samples {
		if len(s.Values) != len(p.SampleTypes) {
			return nil, fmt.Errorf("%w: a sample has %d values for %d types", ErrBadProfile, len(s.Values), len(p.SampleTypes))
		}
	}
	if len(p.SampleTypes) == 0 {
		return nil, fmt.Errorf("%w: no sample types", ErrBadProfile)
	}
	return p, nil
}

// Stack names a sample's functions, innermost first; an unknown location
// or function is "?".
func (p *Profile) Stack(s ProfileSample) []string {
	var out []string
	for _, l := range s.Locations {
		funcs, ok := p.locations[l]
		if !ok || len(funcs) == 0 {
			out = append(out, "?")
			continue
		}
		for _, f := range funcs {
			name := p.functions[f]
			if name == "" {
				name = "?"
			}
			out = append(out, name)
		}
	}
	return out
}

// TypeIndex is the index of a sample type's values, -1 when absent.
func (p *Profile) TypeIndex(typ string) int {
	for i, t := range p.SampleTypes {
		if t.Type == typ {
			return i
		}
	}
	return -1
}

func valueType(b []byte) ([2]int64, error) {
	var vt [2]int64
	d := decoder{b: b}
	for !d.done() {
		num, typ, err := d.field()
		if err != nil {
			return vt, err
		}
		if (num == 1 || num == 2) && typ == 0 {
			v, err := d.varint()
			if err != nil {
				return vt, err
			}
			vt[num-1] = int64(v)
		} else if err := d.skip(typ); err != nil {
			return vt, err
		}
	}
	return vt, nil
}

func sample(b []byte) (ProfileSample, error) {
	var s ProfileSample
	d := decoder{b: b}
	for !d.done() {
		num, typ, err := d.field()
		if err != nil {
			return s, err
		}
		switch num {
		case 1:
			if err := d.repeated(typ, func(v uint64) { s.Locations = append(s.Locations, v) }); err != nil {
				return s, err
			}
		case 2:
			if err := d.repeated(typ, func(v uint64) { s.Values = append(s.Values, int64(v)) }); err != nil {
				return s, err
			}
		default:
			if err := d.skip(typ); err != nil {
				return s, err
			}
		}
	}
	return s, nil
}

func location(b []byte) (id uint64, funcs []uint64, err error) {
	d := decoder{b: b}
	for !d.done() {
		num, typ, err := d.field()
		if err != nil {
			return 0, nil, err
		}
		switch {
		case num == 1 && typ == 0:
			if id, err = d.varint(); err != nil {
				return 0, nil, err
			}
		case num == 4 && typ == 2: // line
			lb, err := d.bytes()
			if err != nil {
				return 0, nil, err
			}
			ld := decoder{b: lb}
			for !ld.done() {
				n, t, err := ld.field()
				if err != nil {
					return 0, nil, err
				}
				if n == 1 && t == 0 {
					f, err := ld.varint()
					if err != nil {
						return 0, nil, err
					}
					funcs = append(funcs, f)
				} else if err := ld.skip(t); err != nil {
					return 0, nil, err
				}
			}
		default:
			if err := d.skip(typ); err != nil {
				return 0, nil, err
			}
		}
	}
	return id, funcs, nil
}

func function(b []byte) (id uint64, name int64, err error) {
	d := decoder{b: b}
	for !d.done() {
		num, typ, err := d.field()
		if err != nil {
			return 0, 0, err
		}
		if (num == 1 || num == 2) && typ == 0 {
			v, err := d.varint()
			if err != nil {
				return 0, 0, err
			}
			if num == 1 {
				id = v
			} else {
				name = int64(v)
			}
		} else if err := d.skip(typ); err != nil {
			return 0, 0, err
		}
	}
	return id, name, nil
}

// decoder reads protocol buffer wire format.
type decoder struct {
	b []byte
	i int
}

func (d *decoder) done() bool { return d.i >= len(d.b) }

func (d *decoder) varint() (uint64, error) {
	var v uint64
	for shift := uint(0); shift < 64; shift += 7 {
		if d.i >= len(d.b) {
			return 0, fmt.Errorf("%w: truncated", ErrBadProfile)
		}
		c := d.b[d.i]
		d.i++
		v |= uint64(c&0x7f) << shift
		if c < 0x80 {
			return v, nil
		}
	}
	return 0, fmt.Errorf("%w: varint too long", ErrBadProfile)
}

func (d *decoder) field() (num, typ int, err error) {
	k, err := d.varint()
	if err != nil {
		return 0, 0, err
	}
	if k>>3 == 0 {
		return 0, 0, fmt.Errorf("%w: field 0", ErrBadProfile)
	}
	return int(k >> 3), int(k & 7), nil
}

func (d *decoder) bytes() ([]byte, error) {
	n, err := d.varint()
	if err != nil {
		return nil, err
	}
	if n > uint64(len(d.b)-d.i) {
		return nil, fmt.Errorf("%w: truncated", ErrBadProfile)
	}
	b := d.b[d.i : d.i+int(n)]
	d.i += int(n)
	return b, nil
}

// repeated reads a repeated integer field, packed or not.
func (d *decoder) repeated(typ int, add func(uint64)) error {
	switch typ {
	case 0:
		v, err := d.varint()
		if err != nil {
			return err
		}
		add(v)
		return nil
	case 2:
		b, err := d.bytes()
		if err != nil {
			return err
		}
		p := decoder{b: b}
		for !p.done() {
			v, err := p.varint()
			if err != nil {
				return err
			}
			add(v)
		}
		return nil
	}
	return fmt.Errorf("%w: wire type %d for integers", ErrBadProfile, typ)
}

func (d *decoder) skip(typ int) error {
	switch typ {
	case 0:
		_, err := d.varint()
		return err
	case 1:
		d.i += 8
	case 2:
		_, err := d.bytes()
		return err
	case 5:
		d.i += 4
	default:
		return fmt.Errorf("%w: wire type %d", ErrBadProfile, typ)
	}
	if d.i > len(d.b) {
		return fmt.Errorf("%w: truncated", ErrBadProfile)
	}
	return nil
}
