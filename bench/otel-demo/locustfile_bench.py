# Load generator for the bench: the OpenTelemetry Demo's own locustfile
# without its ask_agent task. Mounted next to the demo's locustfile.py by
# compose.bench.yaml and selected with LOCUST_LOCUSTFILE.
#
# Core mode does not run the demo's `agent`, so in pass 1 every ask_agent call
# failed (about 110 per run window) and that noise weighed more on the
# verdicts than the flags did. Running the agent instead would need its MCP,
# chatbot and LLM replay services in an 8 GB Docker VM. The demo's files stay
# unchanged.
from locustfile import *  # noqa: F401,F403  (locust finds the User classes here)
import locustfile as _demo

_kept = [t for t in _demo.WebsiteUser.tasks if getattr(t, "__name__", "") != "ask_agent"]
# Fail loudly if the demo renames the task: the noise would silently return.
if not _kept or len(_kept) == len(_demo.WebsiteUser.tasks):
    raise RuntimeError("locustfile_bench: ask_agent task not found in the demo's WebsiteUser")
_demo.WebsiteUser.tasks = _kept
