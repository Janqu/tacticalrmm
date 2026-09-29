from django.urls import path

from . import views, history, delivery

urlpatterns = [
    path("deliveries/", delivery.DeliveryListView.as_view()),
    path("deliveries/<int:pk>/", delivery.DeliveryDetailView.as_view()),
    path("runs/", history.RunListView.as_view()),
    path("runs/<int:pk>/", history.RunDetailView.as_view()),
    path("runs/<int:pk>/compare/", history.RunComparisonView.as_view()),
    path("options/", views.ReportOptionsView.as_view()),
    path("configurations/", views.ConfigurationListView.as_view()),
    path("configurations/<int:pk>/", views.ConfigurationDetailView.as_view()),
    path(
        "client/<int:client_id>/health/",
        views.ClientHealthReportView.as_view(),
    ),
]
