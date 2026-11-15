#!/usr/bin/env python3
"""Count committed Recorder rows in the disposable Bridge publishing test lab."""
import argparse
import json
from pathlib import Path
import sqlite3


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--entity-id", action="append", required=True)
    args = parser.parse_args()
    if not Path("/config/bridge-test-auth.json").is_file():
        raise RuntimeError("This helper requires the disposable Bridge HA test lab")
    with sqlite3.connect("file:/recorder/home-assistant_v2.db?mode=ro", uri=True, timeout=10) as database:
        rows = {entity_id: database.execute(
            "SELECT COUNT(*) FROM states s JOIN states_meta m ON s.metadata_id=m.metadata_id WHERE m.entity_id=?",
            (entity_id,),
        ).fetchone()[0] for entity_id in args.entity_id}
    print(json.dumps(rows, sort_keys=True))


if __name__ == "__main__":
    main()
