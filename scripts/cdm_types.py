"""Writes the table of CDM facts that the bridge's tests hold a returned step to:
for each type that the bridge writes itself, its fields, their types, how many of
each there may be, and whether CDM's JSON writes one as an object with a scheme.
Names and numbers alone; none of the model's text.

    python scripts/cdm_types.py <folder with the .rosetta files of one tag> <tag> > declarant/testdata/cdm-types.json

The files are in finos/common-domain-model, rosetta-source/src/main/rosetta/.
"""
import hashlib
import json
import pathlib
import re
import sys

FILES = ["base-staticdata-identifier-type", "event-common-enum", "event-common-type", "event-workflow-enum", "event-workflow-type"]
TYPES = ["AssignedIdentifier", "BusinessEvent", "EventInstruction", "EventTimestamp", "Identifier", "WorkflowState", "WorkflowStep"]
ENUMS = ["ActionEnum", "EventTimestampQualificationEnum", "WorkflowStatusEnum"]
FIELD = re.compile(r"^    (\w+) (\w+) \((\d+)\.\.(\d+|\*)\)")


def read(folder, tag):
    sums, types, enums = {}, {}, {}
    for name in FILES:
        raw = (folder / (name + ".rosetta")).read_bytes()
        sums[name + ".rosetta"] = hashlib.sha256(raw).hexdigest()
        kind, into, last = None, None, None
        for line in raw.decode("utf-8").splitlines():
            if re.match(r"\S", line):  # a line at the margin begins something, or ends it
                kind = into = last = None
                if found := re.match(r"type (\w+)(?: extends (\w+))?:", line):
                    kind, into = "type", {}
                    if found[1] in TYPES:
                        assert found[1] not in types, found[1]
                        types[found[1]] = {"extends": found[2], "fields": into}
                elif found := re.match(r"enum (\w+)", line):
                    kind, into = "enum", []
                    if found[1] in ENUMS:
                        assert found[1] not in enums, found[1]
                        enums[found[1]] = into
            elif kind == "type" and line.startswith("    condition "):
                kind = None  # the fields stand before the conditions
            elif kind == "type" and (found := FIELD.match(line)):
                last = into[found[1]] = {"type": found[2], "least": int(found[3]),
                                         "most": None if found[4] == "*" else int(found[4]), "scheme": False}
            elif kind == "type" and last and line.strip().startswith("[metadata scheme"):
                last["scheme"] = True
            elif kind == "enum" and (found := re.match(r"    (\w+)(?: |$)", line)):
                into.append(found[1])
    assert sorted(types) == TYPES and sorted(enums) == ENUMS, (sorted(types), sorted(enums))
    return {"model": "finos/common-domain-model", "tag": tag, "sha256": sums, "types": dict(sorted(types.items())), "enums": dict(sorted(enums.items()))}


if __name__ == "__main__":
    sys.stdout.reconfigure(newline="\n")
    print(json.dumps(read(pathlib.Path(sys.argv[1]), sys.argv[2]), indent=1))
