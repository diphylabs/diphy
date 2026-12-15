cmake_minimum_required(VERSION 3.10)
project(DiphySim CXX)
find_package(SoapySDR CONFIG REQUIRED)
SOAPY_SDR_MODULE_UTIL(TARGET diphySim SOURCES SimDevice.cpp)
