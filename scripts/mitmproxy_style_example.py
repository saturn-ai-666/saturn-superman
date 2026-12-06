"""A small module-style addon for scripts/superman_mitmproxy_runner.py."""

from mitmproxy import command, http


class HeaderAddon:
    def load(self, loader):
        loader.add_option("superman_example", bool, True, "example option")

    def request(self, flow: http.HTTPFlow):
        flow.request.headers["X-Superman-Addon"] = "mitmproxy-style"
        if flow.request.content:
            flow.request.headers["X-Superman-Body-Length"] = str(len(flow.request.content))

    def response(self, flow: http.HTTPFlow):
        if flow.response is not None:
            flow.response.headers["X-Superman-Addon-Result"] = "ok"
            flow.response.status_code = 201
            flow.response.content = b"patched-response"

    @command.command("superman.example")
    def example_command(self, value="ok"):
        return {"value": value}


addons = [HeaderAddon()]
