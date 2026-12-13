#!/usr/bin/env python3
"""Check the OpenAPI references, HTTP response headers and Python syntax."""
import ast
import json
from pathlib import Path
import re

ROOT = Path(__file__).resolve().parents[1]


def check_references(value, spec):
    if isinstance(value, dict):
        if '$ref' in value:
            pointer = value['$ref']
            assert pointer.startswith('#/'), 'unexpected external reference'
            target = spec
            for part in pointer[2:].split('/'):
                target = target[part.replace('~1', '/').replace('~0', '~')]
        for child in value.values():
            check_references(child, spec)
    elif isinstance(value, list):
        for child in value:
            check_references(child, spec)


def main():
    spec = json.loads((ROOT / 'contracts/openapi.json').read_text())
    assert spec['openapi'] == '3.1.0'
    check_references(spec, spec)

    operation_ids = set()
    for route, methods in spec['paths'].items():
        placeholders = set(re.findall(r'\{([^}]+)\}', route))
        for operation in methods.values():
            operation_id = operation['operationId']
            assert operation_id not in operation_ids, f'duplicate operationId: {operation_id}'
            operation_ids.add(operation_id)
            parameters = {
                param['name'] for param in operation.get('parameters', [])
                if param['in'] == 'path' and param.get('required')
            }
            assert placeholders == parameters, f'path parameter mismatch: {route}'
            for response in operation['responses'].values():
                assert {'X-Request-Id', 'X-Instance-Id'} <= response['headers'].keys(), route

    assert '/api/v1/auth/sessions' in spec['paths']
    assert '/api/v1/attachments/{attachment_id}' in spec['paths']
    for directory in ('scripts', 'tests'):
        for file in (ROOT / directory).rglob('*.py'):
            ast.parse(file.read_text(), filename=str(file))
    for directory in ('contracts', 'infra'):
        for file in (ROOT / directory).rglob('*.json'):
            json.loads(file.read_text())
    print('PASS: OpenAPI structure, local references and Python syntax.')


if __name__ == '__main__':
    main()
