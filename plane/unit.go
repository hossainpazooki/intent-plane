package plane

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"unicode/utf8"
)

// UnitRecordPayloadType is the DSSE payloadType for a signed unit record
// (CONTRACT.md §2.6, unit records).
const UnitRecordPayloadType = "application/vnd.intent-plane.unit-record+json"

// UnitRecordPayload is the payload of a unit record: the key that owns one
// version of a unit, and the unit specifications issued under that version.
type UnitRecordPayload struct {
	RecordVersion int      `json:"record_version"`
	Unit          string   `json:"unit"`
	Version       int      `json:"version"`
	OwnerKeyID    string   `json:"owner_keyid"`
	Specs         []string `json:"specs"`
	// Statement is a JSON object the plane carries and does not read.
	Statement json.RawMessage `json:"statement"`
}

// ParseUnitRecordPayload strict-parses a unit record payload: exactly its six
// members, each once, spelled so, none null, and nothing after the object, all
// of it valid UTF-8.
func ParseUnitRecordPayload(b []byte) (UnitRecordPayload, error) {
	p, err := parseUnitRecordPayload(b)
	if err != nil {
		return UnitRecordPayload{}, fmt.Errorf("plane: unit record payload: %w", err)
	}
	return p, nil
}

func parseUnitRecordPayload(b []byte) (UnitRecordPayload, error) {
	var p UnitRecordPayload
	// The decoder reads a byte that is not UTF-8 as U+FFFD, so it cannot refuse
	// it. This is about bytes alone: by an escape, two payloads can still read
	// alike.
	if !utf8.Valid(b) {
		return p, errors.New("the payload is not valid UTF-8")
	}
	if err := exactMembers(b, "record_version", "unit", "version", "owner_keyid", "specs", "statement"); err != nil {
		return p, err
	}
	if err := jsonDecoderStrict(b).Decode(&p); err != nil {
		return p, err
	}
	if p.RecordVersion != 1 {
		return p, fmt.Errorf("record_version %d, want 1", p.RecordVersion)
	}
	if err := (UnitRef{Name: p.Unit, Version: p.Version}).check(); err != nil {
		return p, err
	}
	if p.OwnerKeyID == "" {
		return p, errors.New("empty owner_keyid")
	}
	if len(p.Specs) == 0 {
		return p, errors.New("no specs")
	}
	seen := map[string]bool{}
	for _, h := range p.Specs {
		if !hashRe.MatchString(h) {
			return p, fmt.Errorf("spec %q is not a spec hash", h)
		}
		if seen[h] {
			return p, fmt.Errorf("spec %s repeats", h)
		}
		seen[h] = true
	}
	if !bytes.HasPrefix(p.Statement, []byte("{")) {
		return p, errors.New("statement is not a JSON object")
	}
	return p, nil
}

// RecordView is an honored unit record: its payload and its address, the
// lowercase-hex sha256 of its raw payload bytes.
type RecordView struct {
	Payload UnitRecordPayload
	Address string
}

// signedBy reports whether e carries a signature under keyid that verifies
// with the key root holds for that id. Other signatures and their order do not
// matter, which is why Verify, answering with the first signer it can check,
// is not used here.
func (e Envelope) signedBy(root TrustRoot, keyid string, payload []byte) bool {
	pub, ok := root.Keys[keyid]
	if !ok {
		return false
	}
	pae := PAE(e.PayloadType, payload)
	for _, s := range e.Signatures {
		if s.KeyID != keyid {
			continue
		}
		sig, err := base64.StdEncoding.DecodeString(s.Sig)
		if err == nil && ed25519.Verify(pub, pae, sig) {
			return true
		}
	}
	return false
}

// honored applies the test of §2.6 to a record envelope for one unit and
// version, and says why when it fails.
func (s *Store) honored(env Envelope, unit string, version int) (RecordView, error) {
	if env.PayloadType != UnitRecordPayloadType {
		return RecordView{}, fmt.Errorf("plane: payloadType %q, want %q", env.PayloadType, UnitRecordPayloadType)
	}
	payload, err := env.PayloadBytes()
	if err != nil {
		return RecordView{}, err
	}
	p, err := ParseUnitRecordPayload(payload)
	if err != nil {
		return RecordView{}, err
	}
	if p.Unit != unit || p.Version != version {
		return RecordView{}, fmt.Errorf("plane: the record names unit %s version %d, not %s version %d", p.Unit, p.Version, unit, version)
	}
	if !env.signedBy(s.root, p.OwnerKeyID, payload) {
		return RecordView{}, fmt.Errorf("plane: no signature by the record's owner_keyid %q verifies against the trust root", p.OwnerKeyID)
	}
	return RecordView{Payload: p, Address: SpecHash(payload)}, nil
}

func (s *Store) recordPath(unit string, version int) string {
	return filepath.Join(s.dir, fmt.Sprintf("unit.%s.%d.record.json", unit, version))
}

// Record returns the honored record for unit and version, or why there is
// none.
func (s *Store) Record(unit string, version int) (RecordView, error) {
	if err := (UnitRef{Name: unit, Version: version}).check(); err != nil {
		return RecordView{}, fmt.Errorf("plane: %w", err)
	}
	raw, err := os.ReadFile(s.recordPath(unit, version))
	if errors.Is(err, fs.ErrNotExist) {
		return RecordView{}, fmt.Errorf("plane: the store has no record for unit %s version %d", unit, version)
	}
	if err != nil {
		return RecordView{}, fmt.Errorf("plane: read record: %w", err)
	}
	var env Envelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return RecordView{}, fmt.Errorf("plane: record envelope: %w", err)
	}
	return s.honored(env, unit, version)
}

// ErrExists is returned when a file already stands at a record's name.
var ErrExists = errors.New("plane: a record is already filed for that unit and version")

// PublishRecord files a unit record under the unit and version it names, once,
// and returns its address. It files only a record the store would honor whose
// every listed hash is a stored, verified, unrevoked unit specification of that
// unit and version. The file appears under its name already whole, and nothing
// in the store changes or removes it afterwards.
func (s *Store) PublishRecord(env Envelope) (string, error) {
	payload, err := env.PayloadBytes()
	if err != nil {
		return "", err
	}
	p, err := ParseUnitRecordPayload(payload)
	if err != nil {
		return "", err
	}
	rec, err := s.honored(env, p.Unit, p.Version)
	if err != nil {
		return "", err
	}
	for _, h := range p.Specs {
		if err := s.issuedUnder(h, UnitRef{Name: p.Unit, Version: p.Version}); err != nil {
			return "", fmt.Errorf("plane: the record lists %s: %w", h, err)
		}
	}
	raw, err := json.Marshal(env)
	if err != nil {
		return "", err
	}
	// Whole or absent: write and sync under a fresh name, then link that file
	// to the record's name. The link fails if the name is taken.
	name, err := tempRecordName()
	if err != nil {
		return "", err
	}
	tmp := filepath.Join(s.dir, name)
	defer os.Remove(tmp)
	if err := writeSynced(tmp, raw); err != nil {
		return "", err
	}
	if err := os.Link(tmp, s.recordPath(p.Unit, p.Version)); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return "", ErrExists
		}
		return "", err
	}
	return rec.Address, nil
}

// storedSpec returns the specification the store's own envelope at hash holds,
// by the tests Resolve's store path applies: the envelope reads, verifies
// against the trust root, hashes to its name and strict-parses. It asks nothing
// about revocation or records.
func (s *Store) storedSpec(hash string) (SpecPayload, error) {
	if !hashRe.MatchString(hash) {
		return SpecPayload{}, fmt.Errorf("plane: %q is not a spec hash", hash)
	}
	raw, err := os.ReadFile(s.path(hash, ".env.json"))
	if err != nil {
		return SpecPayload{}, fmt.Errorf("plane: the store has no readable envelope for %s", hash)
	}
	var env Envelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return SpecPayload{}, fmt.Errorf("plane: stored envelope: %w", err)
	}
	payload, _, err := env.Verify(s.root, PayloadType)
	if err != nil {
		return SpecPayload{}, err
	}
	if SpecHash(payload) != hash {
		return SpecPayload{}, fmt.Errorf("plane: the envelope stored for %s holds another payload", hash)
	}
	return ParseSpecPayload(payload)
}

// issuedUnder refuses unless the store holds an unrevoked unit specification at
// hash that names unit.
func (s *Store) issuedUnder(hash string, unit UnitRef) error {
	p, err := s.storedSpec(hash)
	if err != nil {
		return err
	}
	if p.Unit == nil || *p.Unit != unit {
		return fmt.Errorf("it is not issued under unit %s version %d", unit.Name, unit.Version)
	}
	if _, revoked := s.RevokedRef(hash); revoked {
		return errors.New("it is revoked")
	}
	return nil
}

// tempRecordName returns a name no earlier call returned and no store pattern
// matches: a file an interrupted filing left behind may be linked to a filed
// record, so it must never be written again.
func tempRecordName() (string, error) {
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return "", err
	}
	return ".tmp-" + hex.EncodeToString(nonce[:]), nil
}

// writeSynced writes raw to a new file at path and syncs it to disk.
func writeSynced(path string, raw []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	_, err = f.Write(raw)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}

var recordFileRe = regexp.MustCompile(`^unit\.([a-z0-9][a-z0-9-]{0,62})\.([1-9][0-9]*)\.record\.json$`)

// Units lists every unit and version that has a file at a record's name, by
// unit and then version; a name whose number is above MaxUnitVersion is no
// record's name. It does not say that any of them is honored: Record
// does.
func (s *Store) Units() ([]UnitRef, error) {
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return nil, err
	}
	var units []UnitRef
	for _, e := range entries {
		m := recordFileRe.FindStringSubmatch(e.Name())
		if m == nil {
			continue
		}
		version, err := strconv.Atoi(m[2])
		if err != nil || version > MaxUnitVersion {
			continue // above the bound on a version (§2.6), so no payload can name it
		}
		units = append(units, UnitRef{Name: m[1], Version: version})
	}
	sort.Slice(units, func(i, j int) bool {
		if units[i].Name != units[j].Name {
			return units[i].Name < units[j].Name
		}
		return units[i].Version < units[j].Version
	})
	return units, nil
}

// StoredUnit returns the unit that the specification stored at hash names;
// named is false if it names none. It says what is stored, not what resolves:
// the store's own envelope is read by the tests Resolve's store path applies,
// one that fails them is an error, and revocation, records and the wire are not
// asked about.
func (s *Store) StoredUnit(hash string) (unit UnitRef, named bool, err error) {
	p, err := s.storedSpec(hash)
	if err != nil || p.Unit == nil {
		return UnitRef{}, false, err
	}
	return *p.Unit, true, nil
}

// TombstoneOf returns the reference of the verified tombstone for hash and the
// key id of one signer, the first whose signature verifies. It finds one exactly
// when RevokedRef finds a verified one, and adds only that key id. A tombstone
// it cannot read it does not find, where RevokedRef answers revoked.
func (s *Store) TombstoneOf(hash string) (ref, keyid string, ok bool) {
	if !hashRe.MatchString(hash) {
		return "", "", false
	}
	raw, err := os.ReadFile(s.path(hash, ".revoked.json"))
	if err != nil {
		return "", "", false
	}
	var tomb Envelope
	if err := json.Unmarshal(raw, &tomb); err != nil {
		return "", "", false
	}
	payload, keyid, err := tomb.Verify(s.root, RevocationPayloadType)
	if err != nil {
		return "", "", false
	}
	rp, err := ParseRevocationPayload(payload)
	if err != nil || rp.Revoke != hash {
		return "", "", false
	}
	return rp.Ref, keyid, true
}

// TombstoneBy returns the reference of the tombstone for hash if that tombstone
// carries a signature under keyid that verifies with the key the trust root
// holds for that id. A tombstone may carry several signatures, and TombstoneOf
// names only the first signer it can check, so whether one key signed is asked
// here. A tombstone it cannot read it does not find.
func (s *Store) TombstoneBy(hash, keyid string) (ref string, ok bool) {
	if !hashRe.MatchString(hash) {
		return "", false
	}
	raw, err := os.ReadFile(s.path(hash, ".revoked.json"))
	if err != nil {
		return "", false
	}
	var tomb Envelope
	if err := json.Unmarshal(raw, &tomb); err != nil || tomb.PayloadType != RevocationPayloadType {
		return "", false
	}
	payload, err := tomb.PayloadBytes()
	if err != nil || !tomb.signedBy(s.root, keyid, payload) {
		return "", false
	}
	rp, err := ParseRevocationPayload(payload)
	if err != nil || rp.Revoke != hash {
		return "", false
	}
	return rp.Ref, true
}

// PayloadUnit says what the store's own envelope at hash shows by its bytes.
// shown is true only if that file reads, is an envelope of the specification
// type whose payload hashes to hash, and the payload passes the parser Resolve
// uses; named then says whether it names a unit, and unit which. It asks for no
// signature and consults no trust root, where StoredUnit does: the hash fixes the
// bytes, so whatever resolves at hash, at any gate, is this payload. It does
// not say whether hash resolves anywhere.
func (s *Store) PayloadUnit(hash string) (unit UnitRef, named, shown bool) {
	if !hashRe.MatchString(hash) {
		return UnitRef{}, false, false
	}
	raw, err := os.ReadFile(s.path(hash, ".env.json"))
	if err != nil {
		return UnitRef{}, false, false
	}
	var env Envelope
	if err := json.Unmarshal(raw, &env); err != nil || env.PayloadType != PayloadType {
		return UnitRef{}, false, false
	}
	payload, err := env.PayloadBytes()
	if err != nil || SpecHash(payload) != hash {
		return UnitRef{}, false, false
	}
	p, err := ParseSpecPayload(payload)
	if err != nil {
		return UnitRef{}, false, false
	}
	if p.Unit == nil {
		return UnitRef{}, false, true
	}
	return *p.Unit, true, true
}
