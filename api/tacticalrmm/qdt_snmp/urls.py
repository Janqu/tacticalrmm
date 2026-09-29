from django.urls import path

from . import views

urlpatterns = [
    path("devices/", views.GetAddSnmpDevices.as_view()),
    path("devices/<int:pk>/", views.GetUpdateDeleteSnmpDevice.as_view()),
    path("presets/", views.GetAddSnmpDevicePresets.as_view()),
    path("presets/<int:pk>/", views.DeleteSnmpDevicePreset.as_view()),
    path("devices/<int:pk>/probe/", views.DeviceProbe.as_view()),
    path("devices/<int:pk>/readings/", views.SnmpDeviceReadings.as_view()),
    path("devices/<int:pk>/counters/", views.SnmpDeviceCounters.as_view()),
    path("discover/", views.DiscoverSnmpDevice.as_view()),
    path("scan/", views.ScanSnmpSubnet.as_view()),
    path("sites/<int:site_id>/probe/", views.SiteProbe.as_view()),
    path("latest/", views.SnmpLatestReadings.as_view()),
    path("alerts/", views.SnmpOpenAlerts.as_view()),
    path("probe/<agent:agent_id>/devices/", views.ProbeDevices.as_view()),
]
