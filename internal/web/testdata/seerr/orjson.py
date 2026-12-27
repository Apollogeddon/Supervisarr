"""What python-overseerr uses of orjson, by the standard library.

Every release of orjson has known vulnerabilities, so requirements.txt leaves it out. Drop this for the real
one once it's fixed.
"""

import json

JSONDecodeError = json.JSONDecodeError
loads = json.loads


def dumps(value, default=None, option=None):
    return json.dumps(value, default=default).encode()
