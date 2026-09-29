from django.urls import path

from . import views, channels

urlpatterns = [
    path("channels/matrix/", channels.MatrixChannels.as_view()),
    path("channels/options/", channels.MatrixChannelOptions.as_view()),
    path("channels/matrix/<int:pk>/", channels.MatrixChannelDetail.as_view()),
    path("channels/matrix/<int:pk>/test/", channels.MatrixChannelTest.as_view()),
    path("channels/matrix/<int:pk>/history/", channels.MatrixChannelHistory.as_view()),
    path("", views.GetAddAlerts.as_view()),
    path("<int:pk>/", views.GetUpdateDeleteAlert.as_view()),
    path("bulk/", views.BulkAlerts.as_view()),
    path("templates/", views.GetAddAlertTemplates.as_view()),
    path("templates/<int:pk>/", views.GetUpdateDeleteAlertTemplate.as_view()),
    path("templates/<int:pk>/related/", views.RelatedAlertTemplate.as_view()),
]
