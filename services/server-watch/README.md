# The server's network watch

`net-watch` runs every minute on the server (systemd timer) and does nothing while there is an IPv4
default route. Without one it configures the interface again (`networkctl reconfigure`), and from the
third check on it restarts `systemd-networkd`.

Why: on 16.12.2026 a test of an OpenHands agent filled the server's memory. `systemd-networkd` ran
into a timeout while setting the DHCP route (`Could not set DHCPv4 route: Connection timed out`), put
the interface into the state `Failed` and left it there. The load was gone after a quarter of an hour,
the network stayed away for six hours until a restart by hand. It does not prevent the overload
itself: new things on the server get a memory limit.

```sh
scp -r services/server-watch <server>:/tmp/
ssh <server> sh /tmp/server-watch/install.sh <interface>   # the one of the default route
ssh <server> journalctl -u net-watch                       # what it did
```

Test: `python services/server-watch/test_net_watch.py` (with stand-ins for `ip` and `networkctl`).
