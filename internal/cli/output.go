package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
)

// Schema is the version of the --json contract (docs: taw-fleet's
// docs/json-contract.md). Every --json output is an object that starts with
// "schema" and "fleet". Adding a field doesn't change it; renaming or
// removing one, or changing a field's type, makes it 2. A reader refuses a
// schema it doesn't know.
const Schema = 1

// writeJSON prints an object output as indented JSON, starting with
// "schema" and "fleet" (the fleet it's about). JSON output is never colored.
func (d Deps) writeJSON(w io.Writer, v any) error {
	body, err := marshal(v)
	if err != nil {
		return err
	}
	if len(body) == 0 || body[0] != '{' {
		return fmt.Errorf("--json output must be an object, not %.20s", body)
	}
	var keys map[string]json.RawMessage
	if err := json.Unmarshal(body, &keys); err != nil {
		return err
	}
	for _, k := range []string{"schema", "fleet"} {
		if _, ok := keys[k]; ok {
			return fmt.Errorf("--json output already has a %q field", k)
		}
	}
	name, err := marshal(d.fleetName())
	if err != nil {
		return err
	}
	// {"schema":…,"fleet":…} + the object's own fields, in their order.
	var b bytes.Buffer
	b.WriteString(`{"schema":` + fmt.Sprint(Schema) + `,"fleet":`)
	b.Write(name)
	rest := bytes.TrimSpace(body[1:])
	if !bytes.Equal(rest, []byte("}")) {
		b.WriteByte(',')
	}
	b.Write(rest)
	var out bytes.Buffer
	if err := json.Indent(&out, b.Bytes(), "", "  "); err != nil {
		return err
	}
	out.WriteByte('\n')
	_, err = w.Write(out.Bytes())
	return err
}

// writeJSONAs prints a list (or a map keyed by site) under key, in an object
// like every other --json output.
func (d Deps) writeJSONAs(w io.Writer, key string, v any) error {
	return d.writeJSON(w, map[string]any{key: v})
}

// fleetName is the fleet every output is about.
func (d Deps) fleetName() string {
	if d.Paths.Fleet.Name == "" {
		return "default"
	}
	return d.Paths.Fleet.Name
}

// marshal is json.Marshal without HTML escaping ("<", ">" and "&" stay).
func marshal(v any) ([]byte, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSpace(b.Bytes()), nil
}
