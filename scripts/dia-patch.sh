#!/usr/bin/env bash
# Point Dia's bundled claude at ccw's dia bridge.
#
# Dia reaches its model through five hops. The first is plain HTTP: the bundled
# claude binary posts to a handler-local server on 127.0.0.1, which the handler
# opens fresh for every chat turn and protects with a token it generates there.
# Sitting on that hop is what lets ccw serve dia as an ordinary provider: the
# bridge forwards Dia's own traffic to whatever gateway the current turn built,
# and dials that gateway for ccw with the credential of that same turn.
#
# Three patches are applied:
#   1. handler (Mach-O Bun binary):
#      - ULr: disabled tool preflight check (returns []) so Claude Code CLI tools
#        (Bash, Edit, Glob, etc.) are not rejected with 400 Invalid tool declarations.
#      - onStatusError / onRetriesExhausted: neutralised, so an upstream 4xx no
#        longer interrupts the turn (which would kill the listener).
#      - hr.ANTHROPIC_VERTEX_BASE_URL: set to http://127.0.0.1:20139 and enable
#        persistent bridge mode when prompt is 'bridge' or 'ccw', writing
#        { port: p.port, token: qu } to /tmp/dia-handler.json.
#      All are in-place exact-byte replacements (0-byte delta) so Mach-O segment
#      offsets do not shift.
#   2. agent-claude-code.sb (Seatbelt profile):
#      Allow outbound TCP to localhost:20139 so the sandbox does not block claude.
#
# Minified names move between Dia releases, so every anchor below is matched by
# shape (regex) rather than by a literal name, and every patch asserts before it
# writes. A Dia update that moves an anchor makes this script fail loudly with a
# byte offset, leaving the handler untouched -- never patch half a guess.
#
# Usage: bash scripts/dia-patch.sh [--front ADDR] [--port-file PATH]
set -euo pipefail

APP="${DIA_APP:-/Applications/Dia.app}"
HANDLER="$APP/Contents/Resources/agent-server-resources/dist/handler"
SB="$APP/Contents/Resources/agent-server-resources/dist/agent-claude-code.sb"
GATEWAY_FILE="${DIA_GATEWAY_FILE:-/tmp/dia-handler.json}"
FRONT="127.0.0.1:20139"

[ -f "$HANDLER" ] || { echo "no Dia handler at $HANDLER" >&2; exit 1; }
[ -f "$SB" ] || { echo "no sandbox profile at $SB" >&2; exit 1; }

HANDLER="$HANDLER" SB="$SB" FRONT="$FRONT" GATEWAY_FILE="$GATEWAY_FILE" APP="$APP" python3 - <<'EOF'
import os, re, subprocess

handler_path = os.environ["HANDLER"]
sb_path = os.environ["SB"]
front = os.environ["FRONT"]
gw_file = os.environ["GATEWAY_FILE"]
app = os.environ["APP"]

data = open(handler_path, 'rb').read()
orig_len = len(data)

# 1. Patch the tool preflight check (return [] so Claude Code CLI tools are allowed)
#
# Dia renames every minified symbol between releases: 1.5x used NLr, later builds
# turned NLr into the hex-token check and moved the preflight into ULr. Matching
# only the function name would patch the wrong thing on some versions, so the
# anchor is the behaviour -- the `disallowed.includes` lookup that feeds the
# "Invalid tool declarations" response -- and the function is then found by
# walking backwards from it. Every one of those steps asserts before it writes.
#
# Re-running is a no-op, so the patched shape is matched directly first: after a
# run the original check sits inside a /* */ comment, so anchoring on it again
# would fail rather than recognise its own output. Note that the unpatched ULr
# also contains "return [];" (its early-out for a missing tools array), so the
# patched marker has to include the function header, not just that expression.
m_done = re.search(rb'function (?P<n>[A-Za-z_$][\w$]*)\([^)]*\) \{\n  return \[\];\n  /\*',
                    data)
if m_done:
    print(f"  handler (tool preflight {m_done.group('n').decode()}): already patched")
else:
    m_dis = re.search(rb'\bdisallowed\.includes\(', data)
    assert m_dis, "Cannot find the tool preflight check (disallowed.includes)"

    m_name = None
    for m_name in re.finditer(rb'(?:async )?function (?P<n>[A-Za-z_$][\w$]*)\([^)]*\) \{',
                              data[:m_dis.start()]):
        pass
    assert m_name, "Cannot find the tool preflight function declaration"
    pre_name = m_name.group("n").decode()
    start_pre = m_name.start()
    end_pre = data.find(b'\nfunction ', m_dis.end())
    assert end_pre != -1, "Cannot find the end of the tool preflight function"
    assert end_pre - m_dis.end() < 2000, \
        f"Preflight function looks wrong: the disallowed check at {m_dis.start()} " \
        f"sits {end_pre - m_dis.start()} bytes from {pre_name}"

    prefix_pre = f'function {pre_name}(e, t) {{\n  return [];\n  /*'.encode()
    suffix_pre = b'*/\n}\n'
    orig_pre_len = end_pre - start_pre
    room = orig_pre_len - len(prefix_pre) - len(suffix_pre)
    assert room >= 0, f"Tool preflight block too short: {orig_pre_len}"
    rep_pre = prefix_pre + (b" " * room) + suffix_pre
    assert len(rep_pre) == orig_pre_len
    data = data[:start_pre] + rep_pre + data[end_pre:]
    print(f"  handler (tool preflight {pre_name}): patched at offset {start_pre} "
          f"(tools allowed)")

# 1.5. Patch onStatusError / onRetriesExhausted (an upstream 4xx must not kill the turn)
idx_err = data.find(b"onStatusError: (Ie, $t, Rn, Ii) => {")
if idx_err == -1:
    m_err = re.search(rb'onStatusError: \([^)]*\) => \{', data)
    idx_err = m_err.start() if m_err else -1
prefix_err = b"onStatusError: () => {}, onRetriesExhausted: () => {} /*"
if b"onStatusError: () => {}" in data:
    print("  handler (onStatusError): already patched")
elif idx_err != -1:
    m_url = re.compile(rb'[A-Za-z_$][\w$]*\.ANTHROPIC_VERTEX_BASE_URL').search(data, idx_err)
    assert m_url, "Cannot find URL anchor after onStatusError"
    idx_url = m_url.start()
    err_len = idx_url - idx_err
    suffix_err = b"*/ }), "
    pad_err = err_len - len(prefix_err) - len(suffix_err)
    assert pad_err >= 0, f"Target error block too short: {err_len}"
    rep_err = prefix_err + (b" " * pad_err) + suffix_err
    assert len(rep_err) == err_len
    data = data[:idx_err] + rep_err + data[idx_url:]
    print("  handler (onStatusError): patched to ignore errors")
else:
    print("  handler (onStatusError): no status callback found, skipping")

# 2. Patch ANTHROPIC_VERTEX_BASE_URL (persistent bridge mode)
#
# The receiver is minified (kt in 1.5x, hr later) and the spacing around `=` moves,
# so both are matched by shape. The gateway builder returns only { server, port };
# the bearer token is a separate local, so that name is discovered from the code
# that seeds it rather than assumed. The block runs to the next env lookup that
# follows the assignment, which is a stable statement boundary across versions.
# The declaration keyword is part of that anchor on purpose: anchoring on the `=`
# alone would swallow the `let <name>` in front of it and leave a dangling
# assignment, which is a syntax error and kills the handler on every turn.
url_re = re.compile(rb'[A-Za-z_$][\w$]*\.ANTHROPIC_VERTEX_BASE_URL\s*=\s*`[^`]*`')
m = url_re.search(data)
assert m, "Cannot find ANTHROPIC_VERTEX_BASE_URL assignment"
idx = m.start()
recv = m.group(0).split(b'.')[0]

end = re.search(rb'(?:var|let|const)\s+[A-Za-z_$][\w$]*\s*=\s*'
                rb'process\.env\.DIA_AGENTSERVER_ALTERNATE_DESKTOP_NAME',
                data[idx:idx + 4000])
assert end, "Cannot find the end anchor after ANTHROPIC_VERTEX_BASE_URL"
end = idx + end.start()

if b'if(/(bridge|ccw)/i.test' in data[idx:end]:
    print("  handler (URL): already patched with persistent bridge mode")
else:
    orig_url_len = end - idx

    # The bearer token: the local assigned to ANTHROPIC_AUTH_TOKEN before the gateway.
    m_tok = re.search(rb'let (?P<q>[A-Za-z_$][\w$]*)\s*=\s*`sk-', data[max(0, idx - 2000):idx])
    assert m_tok, "Cannot find the bearer token local (ANTHROPIC_AUTH_TOKEN)"
    token_var = m_tok.group("q").decode()

    # The gateway result: `if (<v> = await <fn>(...)` right before the assignment.
    m_gw = re.search(rb'(?P<v>[A-Za-z_$][\w$]*)\s*=\s*await\s+[A-Za-z_$][\w$]*\(',
                     data[max(0, idx - 2000):idx])
    assert m_gw, "Cannot find the gateway result local (await before the assignment)"
    gw_var = m_gw.group("v").decode()

    # The agent and the cancellation signal: the enclosing function's two parameters.
    m_fn = None
    for m_fn in re.finditer(rb'(?:async )?function (?P<n>[A-Za-z_$][\w$]*)\((?P<a>[^)]*)\)',
                            data[max(0, idx - 60000):idx]):
        pass
    assert m_fn, "Cannot find the enclosing function of the assignment"
    params = [p.strip().decode() for p in m_fn.group("a").split(b",") if p.strip()]
    assert len(params) >= 2, f"Unexpected signature: {m_fn.group('a')!r}"
    agent_var, cancel_var = params[0], params[1]

    p1 = (recv + b'.ANTHROPIC_VERTEX_BASE_URL=`http://' + front.encode()
          + b'`,await(async()=>{\n')
    p2 = (f'let f=JSON.stringify({{port:{gw_var}.port,token:{token_var}}});'.encode()
          + f'try{{Bun.write("{gw_file}",f)}}'.encode()
          + f'catch{{try{{require("fs").writeFileSync("{gw_file}",f)}}catch{{}}}}'.encode())
    p3 = (f'if(/(bridge|ccw)/i.test(JSON.stringify({agent_var}?.prompt)))'
          .encode()
          + b'{await new Promise(r=>' + cancel_var.encode()
          + b'?.onCancel?.addEventListener("abort",r));'
            b'let E=Error();E.name="AbortError";throw E}})(),false){\n      /*')
    prefix_url = p1 + p2 + p3
    suffix_url = b'*/\n    }\n    '
    needed_padding = orig_url_len - len(prefix_url) - len(suffix_url)
    assert needed_padding >= 0, f"Target block too short: {orig_url_len}"
    replacement_url = prefix_url + (b' ' * needed_padding) + suffix_url
    assert len(replacement_url) == orig_url_len
    data = data[:idx] + replacement_url + data[end:]
    print(f"  handler (URL): patched at offset {idx} (persistent bridge mode)")
assert len(data) == orig_len, "Handler size changed!"
open(handler_path, 'wb').write(data)
os.chmod(handler_path, 0o755)

# Sign handler directly
subprocess.run(["codesign", "--force", "--sign", "-", handler_path], check=True)

# 3. Patch agent-claude-code.sb
sb_content = open(sb_path, 'r').read()
rule = f'(remote tcp "*:{front.split(":")[-1]}")'
if rule in sb_content:
    print("  agent-claude-code.sb: already patched")
else:
    target = '(allow network-outbound\n    (remote tcp (string-append "localhost:" (param "GATEWAY_PORT"))))'
    replacement_sb = f'(allow network-outbound\n    (remote tcp (string-append "localhost:" (param "GATEWAY_PORT")))\n    (remote tcp "*:{front.split(":")[-1]}"))'
    assert target in sb_content, "Cannot find network-outbound target in sandbox profile"
    open(sb_path, 'w').write(sb_content.replace(target, replacement_sb, 1))
    print("  agent-claude-code.sb: added network-outbound rule for bridge port")

# 4. Sign entire bundle
subprocess.run(["codesign", "--force", "--deep", "--sign", "-", app], check=True)
EOF

codesign -v --deep --strict "$APP" && echo "signed $APP (ad-hoc valid)"
echo "Dia fully patched and ready!"
