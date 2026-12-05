"""Limit billable Responses requests; the Meldra child receives a loopback-only token."""
from contextlib import contextmanager
import http.client
import http.server
import json
import os
import secrets
import socket
import stat
import threading
import time
from urllib.parse import urlsplit
import urllib.request


INPUT_BYTES = 128 << 10
OUTPUT_TOKENS = 1024
RESPONSE_BYTES = 2 << 20


def provider_settings(profile):
    if profile is None:
        return tuple(os.environ.get(name, '') for name in ('OPENAI_BASE_URL', 'OPENAI_MODEL', 'OPENAI_API_KEY'))
    with os.fdopen(os.open(profile, os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK), 'rb') as f:
        meta = os.fstat(f.fileno())
        if (not stat.S_ISREG(meta.st_mode) or meta.st_uid != os.getuid() or meta.st_mode & 0o077 or meta.st_size > 16384):
            raise ValueError('expected a private provider file owned by this user')
        config = json.loads(f.read(16385))
    values = tuple(config[k] for k in ('base_url', 'model', 'api_key'))
    if any(not isinstance(v, str) or not v.strip() for v in values):
        raise ValueError('invalid provider file')
    return values


class NoRedirect(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, *args):
        return None


@contextmanager
def bounded_provider(base, key, model, limit, deadline, meter, checkpoint, *, admit=lambda: True):
    url = urlsplit(base)
    if url.scheme != 'https' or not url.hostname or url.username is not None or url.query or url.fragment:
        raise ValueError('RSI provider must be HTTPS with no embedded credentials, query or fragment')
    if not model or not key or limit < 1:
        raise ValueError('live runs require an explicit provider, model, key and positive request budget')
    token = secrets.token_hex(32)
    lock = threading.Lock()
    upstream = urllib.request.build_opener(NoRedirect())

    class Handler(http.server.BaseHTTPRequestHandler):
        def log_message(self, *_args):
            pass

        def do_POST(self):
            if self.path != '/v1/responses' or self.headers.get('Authorization') != 'Bearer ' + token:
                self.send_error(403)
                return
            try:
                size = int(self.headers.get('Content-Length', '0'))
                if not 0 < size <= INPUT_BYTES:
                    raise ValueError()
                payload = json.loads(self.rfile.read(size))
                if payload['model'] != model or any(t['type'] != 'function' for t in payload.get('tools', [])):
                    raise ValueError()
                payload.update(max_output_tokens=OUTPUT_TOKENS, store=False)
                encoded = json.dumps(payload, ensure_ascii=False, separators=(',', ':')).encode()
                if len(encoded) > INPUT_BYTES:
                    raise ValueError()
                with lock:
                    if meter['stop'] or meter['requests'] >= limit or time.monotonic() >= deadline or not admit():
                        meter['stop'] = meter['stop'] or 'provider request or time budget reached'
                        self.send_error(403)
                        return
                    meter['requests'] += 1
                    checkpoint()
                req = urllib.request.Request(base.rstrip('/')+'/responses', data=encoded,
                                             headers={'Authorization': 'Bearer '+key, 'Content-Type': 'application/json',
                                                      'Accept': 'text/event-stream, application/json'})
                if time.monotonic() >= deadline or not admit():
                    with lock:
                        meter['stop'] = 'provider time budget reached before dispatch'
                    self.send_error(403)
                    return
                chunks = bytearray()
                with upstream.open(req, timeout=max(.1, min(60, deadline-time.monotonic()))) as response:
                    while len(chunks) <= RESPONSE_BYTES:
                        remaining = deadline - time.monotonic()
                        if remaining <= 0:
                            raise TimeoutError('provider time budget reached during response')
                        sock = getattr(getattr(getattr(response, 'fp', None), 'raw', None), '_sock', None)
                        if isinstance(sock, socket.socket) and sock.fileno() != -1:
                            sock.settimeout(max(.1, min(60, remaining)))
                        chunk = response.read(min(65536, RESPONSE_BYTES + 1 - len(chunks)))
                        if not chunk:
                            if isinstance(response.length, int) and response.length > 0:
                                raise http.client.IncompleteRead(b'', response.length)
                            break
                        chunks.extend(chunk)
                    if len(chunks) > RESPONSE_BYTES:
                        raise ValueError()
                    body = bytes(chunks)
                    kind = response.headers.get_content_type()
                self.send_response(200)
                self.send_header('Content-Type', kind)
                self.send_header('Content-Length', str(len(body)))
                self.end_headers()
                self.wfile.write(body)
            except (OSError, ValueError, KeyError, TypeError, http.client.HTTPException):
                with lock:
                    meter['stop'] = 'provider or transport failure; automatic retry disabled'
                try:
                    self.send_error(400)
                except OSError:
                    pass

    with http.server.ThreadingHTTPServer(('127.0.0.1', 0), Handler) as server:
        server.daemon_threads = False
        thread = threading.Thread(target=server.serve_forever, daemon=True)
        thread.start()
        try:
            yield {'OPENAI_MODEL': model, 'OPENAI_API_KEY': token,
                   'OPENAI_BASE_URL': f'http://127.0.0.1:{server.server_port}/v1'}
        finally:
            server.shutdown()
            thread.join()
