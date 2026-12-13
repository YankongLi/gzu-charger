"""Prepare the project's unsigned Shortcut for review or signing on macOS."""
import argparse
import ipaddress
import plistlib
import re
from pathlib import Path
from urllib.parse import urlsplit


def query_url(origin):
    value = origin.strip()
    if re.search(r"[^\x21-\x7e]|[\\%?#]", value):
        raise ValueError("Use a public HTTPS origin, without a path, query or fragment.")
    parts = urlsplit(value)
    if (parts.scheme != "https" or not parts.hostname or parts.username is not None
            or parts.path not in ("", "/") or parts.port is not None and not 1 <= parts.port <= 65535):
        raise ValueError("Use a public HTTPS origin, without credentials or an API path.")
    host = parts.hostname
    try:
        address = ipaddress.ip_address(host)
    except ValueError:
        if (not re.fullmatch(r"(?:[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?", host)
                or host.endswith((".local", ".localhost", ".internal"))
                or re.fullmatch(r"[.0-9]+", host)):
            raise ValueError("The Shortcut needs a public hostname.")
    else:
        if not address.is_global or address.is_multicast:
            raise ValueError("The Shortcut needs a public address.")
    return "https://" + parts.netloc + "/api/query"


def prepare(origin, output):
    template = Path(__file__).with_name("贵大充电.shortcut")
    workflow = plistlib.loads(template.read_bytes())
    actions = workflow["WFWorkflowActions"]
    if [a["WFWorkflowActionIdentifier"] for a in actions] != [
        "is.workflow.actions.url", "is.workflow.actions.downloadurl", "is.workflow.actions.showresult"
    ] or actions[1]["WFWorkflowActionParameters"].get("WFHTTPMethod") != "GET":
        raise ValueError("Unexpected template; expected URL, GET and Show Result.")
    actions[0]["WFWorkflowActionParameters"]["WFURLActionURL"] = query_url(origin)
    result = plistlib.dumps(workflow, fmt=plistlib.FMT_BINARY, sort_keys=False)
    with output.open("xb") as stream:
        stream.write(result)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("origin", help="Existing public HTTPS site origin")
    parser.add_argument("output", type=Path, help="New .shortcut file; existing files are not overwritten")
    args = parser.parse_args()
    if args.output.suffix.lower() != ".shortcut":
        parser.error("output must end in .shortcut")
    try:
        prepare(args.origin, args.output)
    except (OSError, ValueError) as error:
        parser.error(str(error))
    print("Prepared an unsigned file; it is not an iCloud installation package.")


if __name__ == "__main__":
    main()
