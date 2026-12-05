"""Valide les exemples contre output.schema.json : python3 -I docs/susan/check.py (code 1 au premier écart)."""
import json
import pathlib
import sys

from jsonschema import Draft202012Validator

here = pathlib.Path(__file__).parent
schema = json.loads((here / "output.schema.json").read_text())
CASES = {"run.json": "run", "run-failed.json": "run", "runs.json": "runs", "event.json": "event", "usage.json": "usage", "error.json": "error", "submission.json": "submission", "login.json": "login", "stack-check.json": "stack_check"}
leaky = {**json.loads((here / "examples/run.json").read_text()), "inputs": [{"change": "secret"}]}
BAD = [("run", {"id": "x"}), ("run", leaky), ("error", {"error": {"code": "autre", "title": "t", "hint": "h"}}),
       ("login", {"login": {"endpoint": "http://127.0.0.1:8090", "config": "/tmp/config.json", "token": "secret"}}),
       ("stack_check", {"verdict": "maybe", "warnings": []})]


def errors(ref, document):
    return list(Draft202012Validator({"$ref": f"#/$defs/{ref}", "$defs": schema["$defs"]}).iter_errors(document))


failed = False
for name, ref in CASES.items():
    found = errors(ref, json.loads((here / "examples" / name).read_text()))
    if found:
        failed = True
        print(f"{name}: {found[0].message}")
for ref, document in BAD:
    if not errors(ref, document):
        failed = True
        print(f"un document invalide de type {ref} est accepté")
print("échec" if failed else "ok")
sys.exit(1 if failed else 0)
