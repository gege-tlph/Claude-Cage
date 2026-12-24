import json
import time
import urllib.error
import urllib.request
from pathlib import Path


# A cold Debian guest (notably under Windows hosts) can need 80-90 seconds
# after the systemd restart before Chromium and its controller report ready
# (#1494). Keep a bounded budget with headroom; a ready browser still returns
# at once.
COLD_START_TIMEOUT = 180
# Most starts are ready within a few seconds: look five times a second at first
# and once a second after that.
QUICK_POLL_SECONDS = 20


def wait(config_path='/etc/workbench/browser-control.json', endpoints=None, timeout=COLD_START_TIMEOUT):
    token = json.loads(Path(config_path).read_text())['token']
    endpoints = endpoints or (
        ('http://127.0.0.1:16080/vnc.html', False),
        ('http://127.0.0.1:18500/health', True),
    )
    opener = urllib.request.build_opener(urllib.request.ProxyHandler({}))
    started = time.monotonic()
    deadline = started + timeout
    while time.monotonic() < deadline:
        try:
            for address, browser in endpoints:
                headers = {'Authorization': 'Bearer ' + token} if browser else {}
                request = urllib.request.Request(address, headers=headers)
                with opener.open(request, timeout=2) as response:
                    if browser and json.loads(response.read(1024)).get('ready') is not True:
                        raise ValueError('Browser is starting')
            return
        except (OSError, ValueError, urllib.error.URLError):
            time.sleep(0.2 if time.monotonic() - started < QUICK_POLL_SECONDS else 1)
    raise SystemExit('Cage browser or display service did not become ready within %d seconds. Inspect the guest service logs and retry.' % timeout)


if __name__ == '__main__':
    wait()
