from django.urls import path
from . import views, attachments

urlpatterns = [
    path("assets/<int:pk>/attachments/", attachments.AttachmentList.as_view()),
    path("assets/<int:pk>/attachments/<int:attachment_id>/", attachments.AttachmentDetail.as_view()),
    path("options/", views.Options.as_view()),
    path("sources/", views.Sources.as_view()),
    path("import/", views.ImportSources.as_view()),
    path("from-agent/<str:agent_id>/", views.AgentAsset.as_view()),
    path("from-snmp/<int:device_id>/", views.SnmpAsset.as_view()),
    path("assets/", views.AssetList.as_view()),
    path("assets/<int:pk>/", views.AssetDetail.as_view()),
    path("assets/<int:pk>/history/", views.AssetHistory.as_view()),
    path("profiles/", views.ProfileList.as_view()),
    path("profiles/<int:pk>/", views.ProfileDetail.as_view()),
    path("export/", views.Export.as_view()),
    path("extract-nameplate/", views.ExtractNameplate.as_view()),
]
