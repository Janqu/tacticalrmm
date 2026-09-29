from decimal import Decimal
from rest_framework import serializers

from agents.models import Agent
from clients.models import Client, Site
from qdt_reports.permissions import visible_sites
from qdt_snmp.models import SnmpDevice

from .models import Asset, DeviceProfile


def validate_attributes(value):
    if not isinstance(value, dict) or len(value) > 50:
        raise serializers.ValidationError("Bis zu 50 benannte Zusatzfelder sind erlaubt.")
    for key, entry in value.items():
        if not isinstance(key, str) or not key.strip() or key != key.strip() or len(key) > 100:
            raise serializers.ValidationError("Feldnamen benötigen 1–100 Zeichen ohne äußere Leerzeichen.")
        if not isinstance(entry, str) or len(entry) > 2000:
            raise serializers.ValidationError("Zusatzwerte müssen Text mit höchstens 2000 Zeichen sein.")
    return value


class ProfileSerializer(serializers.ModelSerializer):
    expected_version = serializers.IntegerField(write_only=True, required=False, min_value=1)
    notes = serializers.CharField(max_length=20000, allow_blank=True, required=False)
    defaults = serializers.JSONField(required=False, validators=[validate_attributes])

    class Meta:
        model = DeviceProfile
        fields = ["id", "client", "name", "category", "manufacturer", "model_name", "documentation_url", "notes", "defaults", "version", "expected_version", "updated_at"]
        read_only_fields = ["version", "updated_at"]

    def __init__(self, *args, **kwargs):
        super().__init__(*args, **kwargs)
        sites = visible_sites(self.context["request"].user)
        self.fields["client"].queryset = Client.objects.filter(pk__in=sites.values("client_id"))

    def validate(self, attrs):
        client = attrs.get("client", getattr(self.instance, "client", None))
        sites = visible_sites(self.context["request"].user)
        if client and Site.objects.filter(client=client).exclude(pk__in=sites).exists():
            raise serializers.ValidationError({"client": "Profiländerungen erfordern Zugriff auf alle Standorte des Kunden."})
        if self.instance and attrs.get("client", self.instance.client) != self.instance.client:
            raise serializers.ValidationError({"client": "Der Kunde eines bestehenden Profils kann nicht geändert werden."})
        if self.instance and attrs.get("category", self.instance.category) != self.instance.category and self.instance.asset_set.exists():
            raise serializers.ValidationError({"category": "Die Kategorie eines zugewiesenen Profils kann nicht geändert werden."})
        return attrs


class AssetSerializer(serializers.ModelSerializer):
    expected_version = serializers.IntegerField(write_only=True, required=False, min_value=1)
    notes = serializers.CharField(max_length=20000, allow_blank=True, required=False)
    attributes = serializers.JSONField(required=False, validators=[validate_attributes])
    client_id = serializers.ReadOnlyField(source="site.client_id")
    client_name = serializers.ReadOnlyField(source="site.client.name")
    site_name = serializers.ReadOnlyField(source="site.name")
    profile_name = serializers.ReadOnlyField(source="profile.name")
    effective_attributes = serializers.SerializerMethodField()
    detected = serializers.SerializerMethodField()
    agent_id = serializers.ReadOnlyField(source="agent.agent_id")
    # Agent's numeric pk is never exposed anywhere else in the API
    # (AgentSerializer explicitly excludes it, AgentTableSerializer's
    # field list omits it) -- every other agent-facing endpoint in this
    # app already keys off the string agent_id (see AgentAsset's
    # from-agent/<str:agent_id>/), so accept/emit the same identifier
    # here instead of the otherwise-unreachable pk.
    agent = serializers.SlugRelatedField(
        slug_field="agent_id", queryset=Agent.objects.none(), required=False, allow_null=True
    )

    class Meta:
        model = Asset
        fields = ["id", "site", "site_name", "client_id", "client_name", "profile", "profile_name", "agent", "snmp_device",
                  "agent_id", "inventory_number", "name", "category", "state", "manufacturer", "model_name", "serial_number", "location",
                  "assigned_to", "supplier", "purchase_date", "purchase_price", "warranty_until", "maintenance_due",
                  "documentation_url", "notes", "attributes", "effective_attributes", "detected", "version", "expected_version", "created_at", "updated_at"]
        read_only_fields = ["version", "created_at", "updated_at"]
        extra_kwargs = {"purchase_price": {"min_value": Decimal("0")}}

    def __init__(self, *args, **kwargs):
        super().__init__(*args, **kwargs)
        sites = visible_sites(self.context["request"].user)
        self.fields["site"].queryset = sites
        self.fields["agent"].queryset = Agent.objects.filter(site__in=sites)
        self.fields["snmp_device"].queryset = SnmpDevice.objects.filter(site__in=sites)
        self.fields["profile"].queryset = DeviceProfile.objects.filter(client_id__in=sites.values("client_id"))

    def validate(self, attrs):
        def value(key):
            return attrs.get(key, getattr(self.instance, key, None))
        site, agent, snmp, profile = (value(k) for k in ("site", "agent", "snmp_device", "profile"))
        if agent and snmp:
            raise serializers.ValidationError("Nur eine technische Quelle darf zugeordnet werden.")
        if site and any(source and source.site_id != site.pk for source in (agent, snmp)):
            raise serializers.ValidationError("Technische Quelle und Geräteakte müssen zum selben Standort gehören.")
        if profile and site and profile.client_id != site.client_id:
            raise serializers.ValidationError({"profile": "Das Profil gehört zu einem anderen Kunden."})
        if profile and profile.category != (value("category") or "other"):
            raise serializers.ValidationError({"profile": "Profil und Gerät benötigen dieselbe Kategorie."})
        if value("purchase_date") and value("warranty_until") and value("warranty_until") < value("purchase_date"):
            raise serializers.ValidationError({"warranty_until": "Garantieende liegt vor dem Kaufdatum."})
        return attrs

    def get_effective_attributes(self, asset):
        return {**(asset.profile.defaults if asset.profile else {}), **asset.attributes}

    def get_detected(self, asset):
        if asset.agent_id:
            agent = asset.agent
            detected = {"source": "agent", "name": agent.hostname, "model": agent.make_model, "serial": agent.serial_number,
                    "os": agent.operating_system, "ram_gb": agent.total_ram, "public_ip": agent.public_ip,
                    "status": agent.status, "last_seen": agent.last_seen.isoformat() if agent.last_seen else None}
            # List rows need only the summary; the device record gets the shared inventory.
            if not isinstance(self.parent, serializers.ListSerializer):
                from qdt_reports.topics import build_inventory
                inventory = build_inventory([agent], include_assets=False)
                detected.update({f"{section} · {label}": value
                                 for _, _, section, label, value in inventory["rows"]})
                detected["Datenstand"] = "Zuletzt gemeldetes Inventar; kein Live-Scan. Letzter Kontakt ist kein Inventarzeitstempel."
            return detected
        if asset.snmp_device_id:
            device = asset.snmp_device
            detected = {"source": "snmp", "name": device.name, "model": device.model_name, "serial": device.serial,
                    "ip": device.ip, "status": device.status, "last_seen": device.last_seen.isoformat() if device.last_seen else None}
            if isinstance(self.parent, serializers.ListSerializer):
                return detected
            snapshot = device.switch_snapshot if device.device_type == "switch" else {}
            if snapshot:
                detected["Switch · Datenstand"] = snapshot.get("collected_at")
                detected["Switch · Unvollständige Abfrage"] = snapshot.get("incomplete")
                labels = {"name": "Name", "alias": "Beschreibung", "if_type": "Interface-Typ (IANA)",
                          "admin_status": "Administration",
                          "oper_status": "Linkstatus",
                          "speed_mbps": "Geschwindigkeit (Mbit/s)", "in_octets": "Empfangen (Bytes, Zähler)",
                          "out_octets": "Gesendet (Bytes, Zähler)", "in_errors": "Empfangsfehler", "out_errors": "Sendefehler",
                          "in_discards": "Verworfen eingehend", "out_discards": "Verworfen ausgehend"}
                for port in snapshot.get("ports", []):
                    for key, label in labels.items():
                        if key in port:
                            value = port[key]
                            if key == "admin_status":
                                value = {1: "Aktiv", 2: "Deaktiviert", 3: "Test"}.get(value, "Unbekannt")
                            elif key == "oper_status":
                                value = {1: "Verbunden", 2: "Getrennt", 3: "Test", 4: "Unbekannt", 5: "Ruhend", 6: "Fehlt", 7: "Unterverbindung getrennt"}.get(value, "Unbekannt")
                            detected[f"Interface {port['index']} · {label}"] = value
                for port in snapshot.get("poe_ports", []):
                    detected[f"PoE {port['group']}/{port['port']} · Versorgung"] = {1: "Deaktiviert", 2: "Sucht Gerät", 3: "Versorgt", 4: "Fehler", 5: "Test", 6: "Sonstiger Fehler"}.get(port["status"], "Unbekannt")
                for group in snapshot.get("poe_power", []):
                    detected[f"PoE Gruppe {group['group']} · Verbrauch (W)"] = group["watts"]
            return detected
        return {}
