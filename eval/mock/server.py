import json, time
from http.server import BaseHTTPRequestHandler, HTTPServer

class H(BaseHTTPRequestHandler):
    def _send(self, obj, code=200):
        b = json.dumps(obj).encode()
        self.send_response(code)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(b)))
        self.end_headers()
        self.wfile.write(b)

    def do_GET(self):
        self._send({"object": "list", "data": [{"id": "gpt-4o-mini", "object": "model"}]})

    def do_POST(self):
        n = int(self.headers.get("Content-Length", 0))
        body = json.loads(self.rfile.read(n) or b"{}")
        print("POST", self.path, flush=True)
        if self.path.endswith("/search"):
            q = body.get("query", "").lower()
            # the plugin puts the claim first, so whichever topic appears first wins
            iv, ip = q.find("version"), q.find("plan")
            if iv != -1 and (ip == -1 or iv < ip):
                self._send({"answer": "The current API version is v4.2.",
                            "results": [
                                {"title": "API changelog", "url": "https://docs.example.test/changelog", "content": "API v4.2 released. v3 is deprecated.", "published_date": "2026-10-20"},
                                {"title": "Migration guide", "url": "https://docs.example.test/migrate", "content": "Upgrade from v3 to v4.2 before March."}]})
            else:
                self._send({"answer": "The Pro plan now costs $25 per month.",
                            "results": [
                                {"title": "Pricing", "url": "https://example.test/pricing", "content": "Pro plan: $25 per month. Team: $60 per seat.", "published_date": "2026-10-28"},
                                {"title": "Blog: price update", "url": "https://example.test/blog/pricing", "content": "As of September the Pro plan is $25/month, up from $20."}]})
            return
        self._send({
            "id": "chatcmpl-mock", "object": "chat.completion", "created": int(time.time()),
            "model": "gpt-4o-mini",
            "choices": [{"index": 0, "finish_reason": "stop",
                         "message": {"role": "assistant",
                                     "content": "The Pro plan costs $20 per month and the API is on version 3. Paris is the capital of France."}}],
            "usage": {"prompt_tokens": 10, "completion_tokens": 22, "total_tokens": 32},
        })

HTTPServer(("0.0.0.0", 9000), H).serve_forever()
