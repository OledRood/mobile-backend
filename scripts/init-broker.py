#!/usr/bin/env python3
"""Generate RabbitMQ certificate identities and the durable job topology."""
import json
import os
from pathlib import Path


os.umask(0o077)
directory = Path(__file__).resolve().parents[1] / "secrets"
vhost = "messenger"
users = []
permissions = []
for role, write, read in (
    ("relay", "^images$", "^$"),
    ("worker", "^$", "^image[.]jobs$"),
):
    username = "broker-" + role
    users.append({"name": username, "password_hash": "", "tags": []})
    permissions.append({
        "user": username, "vhost": vhost, "configure": "^$", "write": write, "read": read,
    })

definitions = {
    "vhosts": [{"name": vhost}],
    "users": users,
    "permissions": permissions,
    "exchanges": [{
        "name": "images", "vhost": vhost, "type": "direct", "durable": True,
        "auto_delete": False, "internal": False, "arguments": {},
    }],
    "queues": [
        {"name": name, "vhost": vhost, "durable": True, "auto_delete": False, "arguments": arguments}
        for name, arguments in (
            ("image.invalid", {}),
            ("image.jobs", {
                "x-queue-type": "classic",
                "x-dead-letter-exchange": "",
                "x-dead-letter-routing-key": "image.invalid",
            }),
        )
    ],
    "bindings": [{
        "source": "images", "vhost": vhost, "destination": "image.jobs",
        "destination_type": "queue", "routing_key": "process", "arguments": {},
    }],
}
temporary = directory / "rabbitmq_definitions.json.tmp"
temporary.write_text(json.dumps(definitions) + "\n")
# The broker reads the definitions as a non-root user from a private host directory.
temporary.chmod(0o644)
temporary.replace(directory / "rabbitmq_definitions.json")
