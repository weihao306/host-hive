Name:           host-hive-server
Version:        %{?version}%{!?version:0.1.0}
Release:        1%{?dist}
Summary:        Host Hive server management console
License:        AGPL-3.0-or-later
URL:            https://github.com/host-hive/host-hive
BuildArch:      %{_arch}
Requires:       systemd
%define _unitdir /usr/lib/systemd/system

%description
Host Hive is a server management console. The executable statically links
its Go and SQLite dependencies and does not require a separate Go runtime.

%install
install -D -m 0755 %{_sourcedir}/host-hive %{buildroot}%{_bindir}/host-hive
install -D -m 0644 %{_sourcedir}/host-hive.service %{buildroot}%{_unitdir}/host-hive.service
install -D -m 0644 %{_sourcedir}/server.json5 %{buildroot}%{_sysconfdir}/host-hive/server.json5

%files
%{_bindir}/host-hive
%{_unitdir}/host-hive.service
%config(noreplace) %{_sysconfdir}/host-hive/server.json5

%post
systemctl daemon-reload >/dev/null 2>&1 || :

%preun
if [ "$1" -eq 0 ]; then
    systemctl --no-reload disable --now host-hive.service >/dev/null 2>&1 || :
fi

%postun
systemctl daemon-reload >/dev/null 2>&1 || :
if [ "$1" -ge 1 ]; then
    systemctl try-restart host-hive.service >/dev/null 2>&1 || :
fi
