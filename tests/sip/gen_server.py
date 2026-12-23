# SPDX-FileCopyrightText: 2026 Yury Gargay
# SPDX-License-Identifier: GPL-3.0-or-later
"""Write the server configuration for the SIP tests (see server_setup.py).

    python gen_server.py OUT_DIR [local|remote|remote-down]
"""
import os
import sys

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
from server_setup import render  # noqa: E402

out = sys.argv[1]
mode = sys.argv[2] if len(sys.argv) > 2 else "local"
for name, content in render(mode).items():
    with open(os.path.join(out, name), "w") as fh:
        fh.write(content)
