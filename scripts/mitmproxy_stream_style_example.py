"""Small dependency-free stream addon used by Superman's bridge tests."""


def websocket_frame(flow):
    if flow.websocket and flow.websocket.messages:
        flow.websocket.messages[0].content = b"patched-websocket"


def tcp_message(flow):
    if flow.messages:
        flow.messages[-1].content = b"patched-tcp"


def udp_message(flow):
    if flow.messages:
        flow.messages[-1].content = b"patched-udp"

