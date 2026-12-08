#!/usr/bin/env python3
"""Strip closed `enum` from bundles for schemas declaring `x-extensible-enum`.

Why (W0-17, oasdiff v1.39.0, measured 2026-12-08):
  oasdiff classifies "enum value added" as an error-level change
  (response-property-enum-value-added) and suggests x-extensible-enum. Measured: oasdiff
  only ignores such a schema when `enum` is ABSENT — with both keys present it still diffs
  `enum`. ErrorCode is intentionally grow-only (00 §5.3), so adding a code must not be a
  false breaking change.

  Stripping `enum` for schemas that declare `x-extensible-enum` lets oasdiff compare every
  other aspect of the contract while staying quiet on vocabulary growth. Removal/typo
  protection is covered by scripts/check-error-codes.sh (Go constants == spec vocabulary);
  the two together form the complete gate.

Requires PyYAML (CI installs it explicitly; do not silently degrade to text scanning).
Usage: python3 scripts/strip-extensible-enums.py <in.yaml> <out.yaml>
"""

import sys


def walk(node):
    removed = 0
    if isinstance(node, dict):
        if 'x-extensible-enum' in node and 'enum' in node:
            node.pop('enum')
            removed += 1
        for value in node.values():
            removed += walk(value)
    elif isinstance(node, list):
        for item in node:
            removed += walk(item)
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
    removed = walk(document)
    with open(target, 'w', encoding='utf-8') as handle:
        yaml.safe_dump(document, handle, allow_unicode=True, sort_keys=False)
    print(f'  stripped enum from {removed} extensible schema(s): {source}')
    return 0


if __name__ == '__main__':
    sys.exit(main())
