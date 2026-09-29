from django.conf import settings
from django.db import models
from django.db.models import Q


CATEGORIES = [(v, v) for v in (
    "computer", "server", "printer", "network", "ups", "nas", "display", "phone",
    "projector", "rack", "cable", "power_supply", "other",
)]
STATES = [(v, v) for v in ("planned", "stock", "active", "repair", "retired", "disposed")]


class DeviceProfile(models.Model):
    client = models.ForeignKey("clients.Client", on_delete=models.PROTECT)
    name = models.CharField(max_length=120)
    category = models.CharField(max_length=20, choices=CATEGORIES, default="other")
    manufacturer = models.CharField(max_length=120, blank=True)
    model_name = models.CharField(max_length=120, blank=True)
    documentation_url = models.URLField(max_length=1000, blank=True)
    notes = models.TextField(blank=True)
    defaults = models.JSONField(default=dict, blank=True)
    version = models.PositiveIntegerField(default=1)
    updated_at = models.DateTimeField(auto_now=True)

    class Meta:
        ordering = ["name", "pk"]
        constraints = [models.UniqueConstraint(fields=["client", "name"], name="inventory_profile_client_name")]


class Asset(models.Model):
    site = models.ForeignKey("clients.Site", on_delete=models.PROTECT)
    profile = models.ForeignKey(DeviceProfile, null=True, blank=True, on_delete=models.PROTECT)
    agent = models.OneToOneField("agents.Agent", null=True, blank=True, on_delete=models.SET_NULL)
    snmp_device = models.OneToOneField("qdt_snmp.SnmpDevice", null=True, blank=True, on_delete=models.SET_NULL)
    inventory_number = models.CharField(max_length=100, unique=True)
    name = models.CharField(max_length=255)
    category = models.CharField(max_length=20, choices=CATEGORIES, default="other")
    state = models.CharField(max_length=20, choices=STATES, default="active")
    manufacturer = models.CharField(max_length=120, blank=True)
    model_name = models.CharField(max_length=120, blank=True)
    serial_number = models.CharField(max_length=255, blank=True)
    location = models.CharField(max_length=255, blank=True)
    assigned_to = models.CharField(max_length=255, blank=True)
    supplier = models.CharField(max_length=255, blank=True)
    purchase_date = models.DateField(null=True, blank=True)
    purchase_price = models.DecimalField(max_digits=12, decimal_places=2, null=True, blank=True)
    warranty_until = models.DateField(null=True, blank=True)
    maintenance_due = models.DateField(null=True, blank=True)
    # date value the last autonomous reminder digest actually fired for;
    # a changed warranty_until/maintenance_due re-arms the reminder even
    # though it already fired once, without ever repeating for the same
    # unchanged date.
    warranty_notified_for = models.DateField(null=True, blank=True)
    maintenance_notified_for = models.DateField(null=True, blank=True)
    documentation_url = models.URLField(max_length=1000, blank=True)
    notes = models.TextField(blank=True)
    attributes = models.JSONField(default=dict, blank=True)
    version = models.PositiveIntegerField(default=1)
    created_at = models.DateTimeField(auto_now_add=True)
    updated_at = models.DateTimeField(auto_now=True)

    class Meta:
        ordering = ["inventory_number", "pk"]
        constraints = [models.CheckConstraint(check=Q(agent__isnull=True) | Q(snmp_device__isnull=True), name="inventory_one_source")]


class AssetEvent(models.Model):
    asset = models.ForeignKey(Asset, related_name="events", on_delete=models.CASCADE)
    actor = models.ForeignKey(settings.AUTH_USER_MODEL, null=True, on_delete=models.SET_NULL)
    actor_name = models.CharField(max_length=255)
    timestamp = models.DateTimeField(auto_now_add=True)
    changes = models.JSONField(default=dict)

    class Meta:
        ordering = ["-timestamp", "-pk"]


class AssetAttachment(models.Model):
    asset = models.ForeignKey(Asset, related_name="attachments", on_delete=models.CASCADE)
    encrypted_name = models.BinaryField()
    encrypted_content = models.BinaryField()
    size = models.PositiveIntegerField()
    uploaded_at = models.DateTimeField(auto_now_add=True)
    uploaded_by = models.ForeignKey(settings.AUTH_USER_MODEL, null=True, on_delete=models.SET_NULL)

    class Meta:
        ordering = ["-uploaded_at", "-pk"]
