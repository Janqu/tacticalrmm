from django.conf import settings
from django.db import models


class ReportConfiguration(models.Model):
    owner = models.ForeignKey(settings.AUTH_USER_MODEL, on_delete=models.CASCADE)
    name = models.CharField(max_length=120)
    configuration = models.JSONField(default=dict)
    updated_at = models.DateTimeField(auto_now=True)

    class Meta:
        ordering = ["name", "pk"]


class ReportRun(models.Model):
    owner = models.ForeignKey(settings.AUTH_USER_MODEL, on_delete=models.CASCADE)
    client = models.ForeignKey("clients.Client", on_delete=models.CASCADE)
    name = models.CharField(max_length=120)
    client_name = models.CharField(max_length=255)
    configuration = models.JSONField(default=dict)
    site_ids = models.JSONField(default=list)
    snapshot = models.JSONField()
    created_at = models.DateTimeField(auto_now_add=True, db_index=True)

    class Meta:
        ordering = ["-created_at", "-pk"]


class ReportDelivery(models.Model):
    owner = models.ForeignKey(settings.AUTH_USER_MODEL, on_delete=models.CASCADE)
    name = models.CharField(max_length=120)
    configuration = models.JSONField()
    site_ids = models.JSONField(default=list)
    recipients = models.JSONField()
    matrix_channels = models.ManyToManyField("alerts.MatrixChannel", blank=True)
    enabled = models.BooleanField(default=True)
    frequency = models.CharField(max_length=7, choices=[
        ("daily", "Daily"), ("weekly", "Weekly"), ("monthly", "Monthly"),
    ])
    run_time = models.TimeField()
    timezone = models.CharField(max_length=64, default="Europe/Berlin")
    weekday = models.PositiveSmallIntegerField(default=0)
    month_day = models.PositiveSmallIntegerField(default=1)
    next_run_at = models.DateTimeField(db_index=True)
    last_attempt_at = models.DateTimeField(null=True)
    last_sent_at = models.DateTimeField(null=True)
    last_status = models.CharField(max_length=20, blank=True)
    last_error = models.CharField(max_length=255, blank=True)

    class Meta:
        ordering = ["name", "pk"]
