#!/usr/bin/env python3
"""Strip closed `enum` from bundles for schemas declaring `x-extensible-enum`.

Why (W0-17, oasdiff v1.39.0, measured 2026-12-08):
  oasdiff classifies "enum value added" as an error-level change
  (response-property-enum-value-added) and suggests x-extensible-enum. Measured: oasdiff
  only ignores such a schema when `enum` is ABSENT — with both keys present it still diffs
  `enum`. ErrorCode is intentionally grow-only (《接口怎么走》), so adding a code must not be a
  false breaking change.

  Stripping `enum` for grow-only schemas lets oasdiff compare every other aspect of the
  contract while staying quiet on vocabulary growth. A schema is grow-only when it
  declares `x-extensible-enum` in that document, or is listed by name in the shared
  `extensible-enums.txt` manifest. The manifest is needed when an already-shipped closed
  enum is first declared extensible: the PR base bundle predates the declaration, so
  both sides must be stripped by schema name for the contract migration to compare
  structurally. ErrorCode removal/typo protection is covered by
  scripts/check-error-codes.sh (Go constants == spec vocabulary); config enums remain
  covered by their domain tests. The steps together form the gate.

Requires PyYAML (CI installs it explicitly; do not silently degrade to text scanning).
Usage: python3 scripts/strip-extensible-enums.py <in.yaml> <out.yaml>
"""

import sys
from pathlib import Path


def grow_only_schema_names():
    manifest = Path(__file__).with_name('extensible-enums.txt')
    if not manifest.exists():
        return set()
    names = set()
    for raw in manifest.read_text(encoding='utf-8').splitlines():
        name = raw.split('#', 1)[0].strip()
        if name:
            names.add(name)
    return names


def walk(node, schema_name=None, grow_only=frozenset()):
    removed = 0
    if isinstance(node, dict):
        if ('x-extensible-enum' in node or schema_name in grow_only) and 'enum' in node:
            node.pop('enum')
            removed += 1
        for key, value in node.items():
            removed += walk(value, key, grow_only)
    elif isinstance(node, list):
        for item in node:
            removed += walk(item, None, grow_only)
    return removed


def main():
    if len(sys.argv) != 3:
        print(__doc__)
        return 2
    try:
        import yaml
    except ImportError:
        print('ERROR: PyYAML is required (CI: pip install --quiet pyyaml)', file=sys.stderr)
        return 3
    source, target = sys.argv[1], sys.argv[2]
    with open(source, encoding='utf-8') as handle:
        document = yaml.safe_load(handle)
    removed = walk(document, None, grow_only_schema_names())
    with open(target, 'w', encoding='utf-8') as handle:
        yaml.safe_dump(document, handle, allow_unicode=True, sort_keys=False)
    print(f'  stripped enum from {removed} extensible schema(s): {source}')
    return 0


if __name__ == '__main__':
    sys.exit(main())
