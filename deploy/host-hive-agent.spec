Name:           host-hive-agent
Version:        %{?version}%{!?version:0.1.0}
Release:        1%{?dist}
Summary:        Host Hive managed host agent
License:        AGPL-3.0-or-later
URL:            https://github.com/host-hive/host-hive
BuildArch:      %{_arch}
Requires:       systemd
%define _unitdir /usr/lib/systemd/system

%description
Host Hive agent reports host metrics and runs fixed, approved management tasks.

%install
install -D -m 0755 %{_sourcedir}/host-hive-agent %{buildroot}%{_bindir}/host-hive-agent
install -D -m 0644 %{_sourcedir}/host-hive-agent.service %{buildroot}%{_unitdir}/host-hive-agent.service
install -D -m 0600 %{_sourcedir}/agent.json5 %{buildroot}%{_sysconfdir}/host-hive/agent.json

%files
%{_bindir}/host-hive-agent
%{_unitdir}/host-hive-agent.service
%config(noreplace) %attr(0600,root,root) %{_sysconfdir}/host-hive/agent.json

%post
systemctl daemon-reload >/dev/null 2>&1 || :

%preun
if [ "$1" -eq 0 ]; then
    systemctl --no-reload disable --now host-hive-agent.service >/dev/null 2>&1 || :
fi

%postun
systemctl daemon-reload >/dev/null 2>&1 || :
if [ "$1" -ge 1 ]; then
    systemctl try-restart host-hive-agent.service >/dev/null 2>&1 || :
fi
