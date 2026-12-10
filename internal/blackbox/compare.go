package blackbox

// Only bounded, extractable byte ranges participate. Identical controller
// names, timestamps, metadata or sample values alone cannot establish a match.
type fingerprint struct {
	sha256 string
	bytes  int64
}

func (c Recording) fingerprint() fingerprint {
	return fingerprint{c.ExtractSHA256, c.End - c.Header.Offset}
}

func (r *Report) markDuplicates() {
	first := make(map[fingerprint]int)
	for i := range r.Recordings {
		c := &r.Recordings[i]
		if c.ExtractSHA256 == "" {
			continue
		}
		key := c.fingerprint()
		c.DuplicateOf = first[key]
		if c.DuplicateOf == 0 {
			first[key] = c.Number
		}
	}
}

// Compare annotates each candidate with the first matching recording number
// in a separately inspected dump. Repeating this call replaces prior matches.
func (r *Report) Compare(reference Report) {
	r.ReferenceSHA256 = reference.SHA256
	first := make(map[fingerprint]int)
	for _, c := range reference.Recordings {
		if c.ExtractSHA256 != "" && first[c.fingerprint()] == 0 {
			first[c.fingerprint()] = c.Number
		}
	}
	for i := range r.Recordings {
		c := &r.Recordings[i]
		c.MatchInReference = first[c.fingerprint()]
	}
}
